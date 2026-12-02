// Package update asks GitHub once a day for the latest stable Plandillo release, so the owner and the
// administrators can be told that a newer one is out. The request carries only the running version in its
// User-Agent; PLANDILLO_UPDATE_CHECK=off turns it off.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const latestURL = "https://api.github.com/repos/huntly-digital/plandillo/releases/latest"

// Release is a newer stable release than the one running.
type Release struct {
	Version string `json:"version"` // 1.0.4
	URL     string `json:"url"`     // the release page with its notes
	Docker  bool   `json:"docker"`  // this server runs from the published image, so the update is a new image
}

type Checker struct {
	current version
	agent   string
	url     string
	client  *http.Client
	docker  bool

	mu     sync.Mutex
	latest *Release
}

// New returns a checker for the running release, or nil for a build that is not a release (dev, main, sha-…):
// those cannot be compared with a release number.
func New(current string) *Checker {
	v, ok := parse(current)
	if !ok {
		return nil
	}
	exe, _ := os.Executable()
	return &Checker{current: v, agent: "Plandillo/" + strings.TrimPrefix(current, "v"), url: latestURL,
		client: &http.Client{Timeout: 15 * time.Second}, docker: exe == "/app/plandillo"} // the Dockerfile's ENTRYPOINT
}

// Run checks a minute after start and then once a day until ctx ends. A failed check is logged and retried next time.
func (c *Checker) Run(ctx context.Context) {
	wait := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 24 * time.Hour
		if err := c.check(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("update check failed", "err", err)
		}
	}
}

// Available is the newer release found by the last check, or nil. A nil checker has none.
func (c *Checker) Available() *Release {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latest
}

func (c *Checker) check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.agent)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %s", res.Status)
	}
	var rel struct {
		Tag        string `json:"tag_name"`
		URL        string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&rel); err != nil {
		return err
	}
	v, ok := parse(rel.Tag)
	var found *Release
	// releases/latest skips drafts and pre-releases already; the checks keep a release candidate out if it ever did not.
	if ok && !rel.Draft && !rel.Prerelease && v.pre == "" && c.current.less(v) && strings.HasPrefix(rel.URL, "https://github.com/") {
		found = &Release{Version: strings.TrimPrefix(rel.Tag, "v"), URL: rel.URL, Docker: c.docker}
	}
	c.mu.Lock()
	c.latest = found
	c.mu.Unlock()
	return nil
}

type version struct {
	n   [3]int
	pre string // "rc.1" for 1.1.0-rc.1, empty for a release
}

// parse reads 1.2.3, v1.2.3 or 1.2.3-rc.1.
func parse(s string) (version, bool) {
	var v version
	s, v.pre, _ = strings.Cut(strings.TrimPrefix(s, "v"), "-")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v.n[i] = n
	}
	return v, true
}

// less reports a < b. A pre-release comes before its release (1.1.0-rc.1 < 1.1.0); two pre-releases of the same
// number count as equal, which only matters for a release candidate, never offered by Run.
func (a version) less(b version) bool {
	for i := range a.n {
		if a.n[i] != b.n[i] {
			return a.n[i] < b.n[i]
		}
	}
	return a.pre != "" && b.pre == ""
}
