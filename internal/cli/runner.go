package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// runnerConfig is runner.json next to cli.json: the runner token and where each repository is checked out.
type runnerConfig struct {
	URL      string            `json:"url,omitempty"`   // the board; default as for other commands
	Token    string            `json:"token,omitempty"` // plr_…, from Settings → Codex runner; PLANDILLO_RUNNER_TOKEN wins
	Repos    map[string]string `json:"repos"`           // repository as in Project settings → local checkout
	Name     string            `json:"name,omitempty"`  // shown on the card; default: the host name
	Codex    string            `json:"codex,omitempty"` // the codex executable; default "codex"
	Approval string            `json:"approval_policy,omitempty"`
	Sandbox  string            `json:"sandbox,omitempty"`
}

type runnerLaunch struct {
	ID     int64  `json:"id"`
	Task   string `json:"task"`
	Repo   string `json:"repo"`
	Prompt string `json:"prompt"`
}

func (a *app) runnerConfigPath() (string, error) {
	if p := a.getenv("PLANDILLO_RUNNER_CONFIG"); p != "" {
		return p, nil
	}
	p, err := a.configPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "runner.json"), nil
}

func (a *app) loadRunner() (*runnerConfig, string, error) {
	path, err := a.runnerConfigPath()
	if err != nil {
		return nil, "", err
	}
	cfg := &runnerConfig{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", usageError("no runner config at %s: create it with the token and repos (plandillo-setup skill, Codex runner)", path)
	}
	if err == nil {
		err = json.Unmarshal(b, cfg)
	}
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	if t := a.getenv("PLANDILLO_RUNNER_TOKEN"); t != "" {
		cfg.Token = t
	}
	if !strings.HasPrefix(cfg.Token, "plr_") {
		return nil, "", usageError("%s: token must be the runner token (plr_…) from Settings → Codex runner", path)
	}
	repos := map[string]string{}
	for repo, dir := range cfg.Repos {
		if githubShort(repo) {
			repo = "https://github.com/" + repo // as the board stores owner/name
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() || !filepath.IsAbs(dir) {
			return nil, "", usageError("%s: repos[%q] must be the absolute path of a checkout, got %q", path, repo, dir)
		}
		repos[repo] = dir
	}
	if len(repos) == 0 {
		return nil, "", usageError("%s: repos is empty: map each repository to its local checkout", path)
	}
	cfg.Repos = repos
	if cfg.Name == "" {
		host, _ := os.Hostname()
		cfg.Name = strings.TrimSuffix(host, ".local")
		if r := []rune(cfg.Name); len(r) > maxRunnerName { // the board accepts up to maxRunnerName characters
			cfg.Name = string(r[:maxRunnerName])
		}
	} else if utf8.RuneCountInString(cfg.Name) > maxRunnerName {
		return nil, "", usageError("%s: name must be up to %d characters", path, maxRunnerName)
	}
	if cfg.Codex == "" {
		cfg.Codex = "codex"
	}
	if cfg.Approval == "" {
		cfg.Approval = "never" // nobody is there to approve; the sandbox below bounds what Codex may do
	}
	if cfg.Sandbox == "" {
		cfg.Sandbox = "workspace-write"
	}
	return cfg, path, nil
}

func githubShort(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && owner != "" && name != "" && !strings.Contains(name, "/") && !strings.Contains(repo, ":")
}

// maxRunnerName matches the board's limit on a runner's name.
const maxRunnerName = 64

// runner keeps asking the board for launches (the board never connects to this computer) and starts each in Codex.
func (a *app) runner(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usageError("usage: plandillo-cli runner (settings in runner.json, see plandillo-setup)")
	}
	cfg, path, err := a.loadRunner()
	if err != nil {
		return err
	}
	base := cfg.URL
	if base == "" {
		cli, err := a.loadConfig()
		if err != nil {
			return err
		}
		if base, err = a.target(cli); err != nil {
			return err
		}
	} else if base, err = normalizeURL(base); err != nil {
		return err
	}
	b := &runnerBoard{url: base, token: cfg.Token, http: &http.Client{Timeout: 90 * time.Second}}
	repos := make([]string, 0, len(cfg.Repos))
	for r := range cfg.Repos {
		repos = append(repos, r)
	}
	a.logf("runner %q: %d repositories from %s, asking %s for launches (Ctrl+C stops)", cfg.Name, len(repos), path, base)
	var mu sync.Mutex
	active := map[int64]bool{}
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		mu.Lock()
		ids := make([]int64, 0, len(active))
		for id := range active {
			ids = append(ids, id)
		}
		mu.Unlock()
		l, err := b.claim(ctx, cfg.Name, repos, ids)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			// Only a network failure or a busy board is worth retrying; a refused request would fail forever.
			var e *exitError
			if !errors.As(err, &e) || e.code != exitNetwork {
				return err
			}
			a.logf("runner: %v; retrying in 5 s", err)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if l == nil {
			continue
		}
		mu.Lock()
		active[l.ID] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.launch(ctx, b, cfg, *l)
			mu.Lock()
			delete(active, l.ID)
			mu.Unlock()
		}()
	}
	return nil
}

func (a *app) launch(ctx context.Context, b *runnerBoard, cfg *runnerConfig, l runnerLaunch) {
	// Reports still go out after Ctrl+C, so the card says the launch failed instead of waiting for the timeout.
	report := func(state, thread, msg string) error {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return b.report(rctx, l.ID, map[string]string{"state": state, "thread_id": thread, "error": msg})
	}
	dir := cfg.Repos[l.Repo]
	a.logf("runner: %s → Codex in %s", l.Task, dir)
	var thread string
	err := codexThread(ctx, cfg.Codex, dir, cfg.Approval, cfg.Sandbox, l.Prompt, func(id string) error {
		thread = id
		a.logf("runner: %s → codex://threads/%s", l.Task, id)
		return report("running", id, "")
	})
	if err == nil {
		err = report("done", thread, "")
	} else {
		a.logf("runner: %s failed: %v", l.Task, err)
		err = report("failed", thread, err.Error())
	}
	if err != nil {
		a.logf("runner: report %s: %v", l.Task, err)
	}
}

func (a *app) logf(format string, args ...any) {
	_, _ = fmt.Fprintln(a.stderr, time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// runnerBoard calls /api/runner/* with the runner token; it is sent only to url.
type runnerBoard struct {
	url, token string
	http       *http.Client
}

func (b *runnerBoard) claim(ctx context.Context, name string, repos []string, active []int64) (*runnerLaunch, error) {
	var l runnerLaunch
	ok, err := b.post(ctx, "/api/runner/claim", map[string]any{"runner": name, "repos": repos, "active": active}, &l)
	if err != nil || !ok {
		return nil, err
	}
	return &l, nil
}

func (b *runnerBoard) report(ctx context.Context, id int64, body map[string]string) error {
	_, err := b.post(ctx, "/api/runner/launches/"+strconv.FormatInt(id, 10), body, nil)
	return err
}

// post returns false for 204 No Content.
func (b *runnerBoard) post(ctx context.Context, path string, body, out any) (bool, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url+path, bytes.NewReader(buf))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := b.http.Do(req)
	if err != nil {
		return false, &exitError{exitNetwork, fmt.Sprintf("network: %s did not answer: %v", b.url, err)}
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return false, &exitError{exitNetwork, fmt.Sprintf("network: reading the answer of %s: %v", b.url, err)}
	}
	if res.StatusCode == http.StatusNoContent {
		return false, nil
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		code := exitTool
		switch {
		case res.StatusCode == 401 || res.StatusCode == 403:
			code = exitAuth
		case res.StatusCode >= 500 || res.StatusCode == 429 || res.StatusCode == 408:
			code = exitNetwork // the board is busy or restarting: worth retrying
		}
		return false, &exitError{code, fmt.Sprintf("%s: %s (HTTP %d)", e.Error.Code, e.Error.Message, res.StatusCode)}
	}
	if out == nil {
		return true, nil
	}
	return true, json.Unmarshal(data, out)
}
