package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plandillo/internal/service"
	"plandillo/internal/store"
)

// The test binary doubles as a fake `codex app-server` (no real Codex in tests): the runner starts os.Args[0].
func TestMain(m *testing.M) {
	if log := os.Getenv("PLANDILLO_FAKE_CODEX"); log != "" {
		os.Exit(fakeAppServer(os.Stdin, os.Stdout, log, os.Getenv("PLANDILLO_FAKE_CODEX_TURN")))
	}
	os.Exit(m.Run())
}

const fakeThread = "019a7c3e-0000-7000-8000-00000000c0de"

// fakeAppServer speaks the documented handshake, thread/start, turn/start, one approval request and turn/completed,
// and writes every line it receives to log. turn is the final turn status ("completed" when empty).
func fakeAppServer(in io.Reader, out io.Writer, log, turn string) int {
	f, err := os.Create(log)
	if err != nil {
		return 1
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		_, _ = fmt.Fprintln(f, sc.Text())
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			return 2
		}
		reply := func(result any) { _ = enc.Encode(map[string]any{"id": m.ID, "result": result}) }
		switch m.Method {
		case "initialize":
			reply(map[string]any{"userAgent": "fake"})
		case "initialized":
		case "thread/start":
			reply(map[string]any{"thread": map[string]any{"id": fakeThread}, "model": "fake"})
			_ = enc.Encode(map[string]any{"method": "thread/started", "params": map[string]any{"thread": map[string]any{"id": fakeThread}}})
		case "turn/start":
			reply(map[string]any{"turn": map[string]any{"id": "turn_1", "status": "inProgress"}})
			_ = enc.Encode(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"delta": "working"}})
			_ = enc.Encode(map[string]any{"id": "srv-1", "method": "item/commandExecution/requestApproval", "params": map[string]any{"threadId": fakeThread}})
		case "":
			if string(m.ID) != `"srv-1"` {
				return 3
			}
			status := map[string]any{"id": "turn_1", "status": "completed"}
			if turn != "" {
				status = map[string]any{"id": "turn_1", "status": turn, "error": map[string]any{"message": "usage limit reached"}}
			}
			_ = enc.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": fakeThread, "turn": status}})
		default:
			return 4
		}
	}
	return 0
}

func runnerBoardWithLaunch(t *testing.T) (*board, string, store.Launch, string) {
	t.Helper()
	b := newBoard(t)
	ctx := context.Background()
	p, err := b.svc.CreateProject(ctx, service.ActorDenis, service.ProjectInput{Name: "App", Key: "APP", Repo: "acme/app"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.svc.CreateTasks(ctx, service.ActorDenis, []service.NewTask{{Project: p.Key, Title: "fix"}}); err != nil {
		t.Fatal(err)
	}
	l, _, err := b.svc.QueueLaunch(ctx, "APP-01", "en")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := b.svc.CreateRunnerToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkout := t.TempDir()
	cfg, _ := json.Marshal(map[string]any{"token": tok, "repos": map[string]string{"acme/app": checkout}, "codex": os.Args[0], "name": "test-mac"})
	path := filepath.Join(t.TempDir(), "runner.json")
	if err := os.WriteFile(path, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	b.env["PLANDILLO_RUNNER_CONFIG"] = path
	return b, checkout, l, tok
}

// runUntil runs plandillo-cli runner until the launch leaves the open states, then stops it like Ctrl+C.
func runUntil(t *testing.T, b *board) (store.Launch, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr bytes.Buffer
	exit := make(chan int, 1)
	go func() {
		exit <- Run(ctx, []string{"runner"}, strings.NewReader(""), io.Discard, &stderr, func(k string) string { return b.env[k] })
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		l, err := b.svc.TaskLaunch(context.Background(), "APP-01")
		if err != nil {
			t.Fatal(err)
		}
		if l.State == "done" || l.State == "failed" {
			cancel()
			if code := <-exit; code != exitOK {
				t.Fatalf("runner exit %d: %s", code, stderr.String())
			}
			return *l, stderr.String()
		}
		if time.Now().After(deadline) {
			t.Fatalf("launch still %s: %s", l.State, stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The runner claims the launch, starts a thread in the mapped checkout with approvals off and a workspace sandbox,
// sends the board's template prompt as the first message, answers the approval request with an error and reports
// the thread.
func TestRunnerStartsCodexThread(t *testing.T) {
	b, checkout, _, tok := runnerBoardWithLaunch(t)
	wantPrompt, err := service.LaunchPrompt("en", "APP-01")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("PLANDILLO_FAKE_CODEX", log)
	l, stderr := runUntil(t, b)
	if l.State != "done" || l.ThreadID != fakeThread || l.Runner != "test-mac" {
		t.Fatalf("launch: %+v\n%s", l, stderr)
	}
	if strings.Contains(stderr, tok) || strings.Contains(stderr, "Take Plandillo task") {
		t.Fatalf("the runner logged the token or the prompt: %s", stderr)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	var methods []string
	var start, turn struct {
		Params struct {
			Cwd, ApprovalPolicy, Sandbox, ThreadID string
			Input                                  []struct{ Type, Text string }
		}
	}
	for _, line := range lines {
		var m struct{ Method string }
		_ = json.Unmarshal([]byte(line), &m)
		methods = append(methods, m.Method)
		switch m.Method {
		case "thread/start":
			_ = json.Unmarshal([]byte(line), &start)
		case "turn/start":
			_ = json.Unmarshal([]byte(line), &turn)
		}
	}
	if strings.Join(methods, ",") != "initialize,initialized,thread/start,turn/start," {
		t.Fatalf("protocol: %v", methods)
	}
	if !strings.Contains(lines[len(lines)-1], `"error"`) {
		t.Fatalf("approval request not refused: %s", lines[len(lines)-1])
	}
	if start.Params.Cwd != checkout || start.Params.ApprovalPolicy != "never" || start.Params.Sandbox != "workspace-write" {
		t.Fatalf("thread/start: %+v", start.Params)
	}
	if turn.Params.ThreadID != fakeThread || len(turn.Params.Input) != 1 || turn.Params.Input[0].Type != "text" || turn.Params.Input[0].Text != wantPrompt {
		t.Fatalf("turn/start: %+v", turn.Params)
	}
}

// A failed turn fails the launch with Codex's message and keeps the thread for reopening.
func TestRunnerReportsFailedTurn(t *testing.T) {
	b, _, _, _ := runnerBoardWithLaunch(t)
	t.Setenv("PLANDILLO_FAKE_CODEX", filepath.Join(t.TempDir(), "codex.log"))
	t.Setenv("PLANDILLO_FAKE_CODEX_TURN", "failed")
	l, _ := runUntil(t, b)
	if l.State != "failed" || l.ThreadID != fakeThread || !strings.Contains(l.Error, "usage limit reached") {
		t.Fatalf("launch: %+v", l)
	}
}

// A runner config without a token or with a missing checkout is a usage error, and a revoked token stops the runner.
func TestRunnerConfigAndAuth(t *testing.T) {
	b, checkout, _, tok := runnerBoardWithLaunch(t)
	path := b.env["PLANDILLO_RUNNER_CONFIG"]
	write := func(cfg map[string]any) {
		t.Helper()
		data, err := json.Marshal(cfg) // escapes Windows paths
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A runner that keeps retrying would hang the test; the deadline makes it fail with what it saw instead.
	run := func() (int, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out, errb bytes.Buffer
		code := Run(ctx, []string{"runner"}, strings.NewReader(""), &out, &errb, func(k string) string { return b.env[k] })
		return code, errb.String()
	}
	for _, cfg := range []map[string]any{
		{"repos": map[string]string{"acme/app": checkout}},
		{"token": "plr_x", "repos": map[string]string{"acme/app": "relative"}},
		{"token": "plr_x", "repos": map[string]string{}},
	} {
		write(cfg)
		if code, errs := run(); code != exitUsage {
			t.Fatalf("%v: exit %d %s", cfg, code, errs)
		}
	}
	write(map[string]any{"token": "plr_x", "name": strings.Repeat("n", 65), "repos": map[string]string{"acme/app": checkout}})
	if code, errs := run(); code != exitUsage || !strings.Contains(errs, "name must be up to 64") {
		t.Fatalf("long name: exit %d %s", code, errs)
	}
	write(map[string]any{"token": "plr_revoked", "repos": map[string]string{"acme/app": checkout}})
	if code, errs := run(); code != exitAuth || !strings.Contains(errs, "unauthorized") {
		t.Fatalf("wrong token: exit %d %s", code, errs)
	}
	// A request the board refuses (here: more than 100 repositories) stops the runner instead of retrying forever.
	many := map[string]string{}
	for i := range 101 {
		many[fmt.Sprintf("acme/app%d", i)] = checkout
	}
	write(map[string]any{"token": tok, "repos": many})
	if code, errs := run(); code != exitTool || strings.Contains(errs, "retrying") {
		t.Fatalf("refused claim: exit %d %s", code, errs)
	}
}
