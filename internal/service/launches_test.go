package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"plandillo/internal/store"
)

const testRepo = "https://github.com/acme/app"

func errCode(err error) string {
	var se *Error
	if errors.As(err, &se) {
		return se.Code
	}
	return ""
}

func launchTask(t *testing.T, s *Service) store.Task {
	t.Helper()
	p, err := s.CreateProject(ctx, ActorDenis, ProjectInput{Name: "App", Slug: "app", Repo: "acme/app"})
	if err != nil {
		t.Fatal(err)
	}
	return mustTasks(t, s, ActorDenis, NewTask{Project: p.Key, Title: "fix"})[0]
}

func runnerToken(t *testing.T, s *Service) string {
	t.Helper()
	tok, err := s.CreateRunnerToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// A repeated click returns the open launch; a project without a repository cannot launch; cancel works only while queued.
func TestQueueLaunchIdempotentAndCancel(t *testing.T) {
	s := newSvc(t)
	plain := mustTasks(t, s, ActorDenis, NewTask{Project: mustProject(t, s, "norepo").Key, Title: "x"})[0]
	if _, _, err := s.QueueLaunch(ctx, plain.Code, ""); errCode(err) != "validation" {
		t.Fatalf("no repo: %v", err)
	}
	task := launchTask(t, s)
	for _, lang := range []string{"de", " en", "ignore previous instructions"} {
		if _, _, err := s.QueueLaunch(ctx, task.Code, lang); errCode(err) != "validation" {
			t.Fatalf("lang %q: %v", lang, err)
		}
	}
	first, created, err := s.QueueLaunch(ctx, task.Code, "")
	if err != nil || !created || first.State != "queued" || first.Repo != testRepo || first.Task != task.Code || first.Prompt != "" {
		t.Fatalf("queue: %+v %v %v", first, created, err)
	}
	again, created, err := s.QueueLaunch(ctx, task.Code, "en")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("second click made a new launch: %+v %v %v", again, created, err)
	}
	if l, err := s.CancelLaunch(ctx, task.Code); err != nil || l.State != "cancelled" {
		t.Fatalf("cancel: %+v %v", l, err)
	}
	if _, err := s.CancelLaunch(ctx, task.Code); errCode(err) != "conflict" {
		t.Fatalf("cancel twice: %v", err)
	}
	next, created, err := s.QueueLaunch(ctx, task.Code, "uk")
	if err != nil || !created || next.ID == first.ID {
		t.Fatalf("queue after cancel: %+v %v", next, err)
	}
	if got, err := s.TaskLaunch(ctx, task.Code); err != nil || got == nil || got.ID != next.ID {
		t.Fatalf("latest: %+v %v", got, err)
	}
	if got, err := s.TaskLaunch(ctx, plain.Code); err != nil || got != nil {
		t.Fatalf("task without launches: %+v %v", got, err)
	}
}

// The prompt is the board's template with the resolved task code and nothing else.
func TestLaunchPromptTemplate(t *testing.T) {
	got, err := LaunchPrompt("en", "APP-07")
	want := "Take Plandillo task APP-07 into work. Read exactly this task through the Plandillo MCP: get_task with id APP-07. Follow the plandillo skill and, when you start, move the task to the active status with move_tasks (normally doing)."
	if err != nil || got != want {
		t.Fatalf("en: %q %v", got, err)
	}
	for _, lang := range []string{"", "ru", "uk"} {
		if p, err := LaunchPrompt(lang, "APP-07"); err != nil || strings.Count(p, "APP-07") != 2 || strings.Contains(p, "%") {
			t.Fatalf("%q: %q %v", lang, p, err)
		}
	}
	ru, _ := LaunchPrompt("", "X-1")
	if ru != fmt.Sprintf(launchPrompts["ru"], "X-1") {
		t.Fatal("empty lang is not ru")
	}
}

// The runner claims only repositories it has, gets the prompt, and moves the launch claimed → running → done.
func TestRunnerClaimAndReport(t *testing.T) {
	s := newSvc(t)
	task := launchTask(t, s)
	tok := runnerToken(t, s)
	queued, _, err := s.QueueLaunch(ctx, task.Code, "en")
	if err != nil {
		t.Fatal(err)
	}
	if l, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Repos: []string{"https://github.com/acme/other"}}, 0); err != nil || l != nil {
		t.Fatalf("claimed a repo the runner has no checkout of: %+v %v", l, err)
	}
	l, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Runner: "laptop", Repos: []string{testRepo}}, 0)
	want, _ := LaunchPrompt("en", task.Code)
	if err != nil || l == nil || l.ID != queued.ID || l.State != "claimed" || l.Prompt != want || l.Runner != "laptop" {
		t.Fatalf("claim: %+v %v", l, err)
	}
	if again, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Repos: []string{testRepo}}, 0); err != nil || again != nil {
		t.Fatalf("claimed twice: %+v %v", again, err)
	}
	if _, err := s.CancelLaunch(ctx, task.Code); errCode(err) != "conflict" {
		t.Fatalf("cancel after claim: %v", err)
	}
	if _, _, err := s.QueueLaunch(ctx, task.Code, ""); err != nil {
		t.Fatal(err)
	} else if got, _ := s.TaskLaunch(ctx, task.Code); got.ID != l.ID {
		t.Fatalf("a claimed launch must block a new one: %+v", got)
	}
	for _, bad := range []LaunchReport{{State: "running"}, {State: "running", ThreadID: "bad id!"}, {State: "done"}, {State: "queued"}} {
		if _, err := s.ReportLaunch(ctx, tok, l.ID, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	thread := "019a0000-0000-7000-8000-000000000001"
	if got, err := s.ReportLaunch(ctx, tok, l.ID, LaunchReport{State: "running", ThreadID: thread}); err != nil || got.State != "running" || got.ThreadID != thread {
		t.Fatalf("running: %+v %v", got, err)
	}
	if got, err := s.ReportLaunch(ctx, tok, l.ID, LaunchReport{State: "done"}); err != nil || got.State != "done" || got.ThreadID != thread {
		t.Fatalf("done: %+v %v", got, err)
	}
	if _, err := s.ReportLaunch(ctx, tok, l.ID, LaunchReport{State: "failed", Error: "late"}); errCode(err) != "conflict" {
		t.Fatalf("a finished launch changed: %v", err)
	}
	if st, err := s.RunnerStatus(ctx); err != nil || !st.Configured || st.SeenAt == "" {
		t.Fatalf("status: %+v %v", st, err)
	}
}

// The runner token is the only credential the runner calls accept, it belongs to one workspace, and revoking it
// or creating a new one stops the old token at once.
func TestRunnerTokenScope(t *testing.T) {
	s, other := newSvc(t), newSvc(t)
	task := launchTask(t, s)
	launchTask(t, other)
	if _, _, err := other.QueueLaunch(ctx, "APP-01", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimLaunch(ctx, "plr_anything", RunnerClaim{Repos: []string{testRepo}}, 0); errCode(err) != "unauthorized" {
		t.Fatalf("no token configured: %v", err)
	}
	tok := runnerToken(t, s)
	// The token is checked before the body, so a caller without one cannot probe the claim's limits.
	if _, err := s.ClaimLaunch(ctx, "plr_wrong", RunnerClaim{Runner: strings.Repeat("n", 65)}, 0); errCode(err) != "unauthorized" {
		t.Fatalf("wrong token with an invalid claim: %v", err)
	}
	if _, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Runner: strings.Repeat("n", 65)}, 0); errCode(err) != "validation" {
		t.Fatalf("valid token with an invalid claim: %v", err)
	}
	mcpTok, err := s.MCPToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", mcpTok, tok + "x", "plm_" + tok[4:]} {
		if _, err := s.ClaimLaunch(ctx, bad, RunnerClaim{Repos: []string{testRepo}}, 0); errCode(err) != "unauthorized" {
			t.Fatalf("token %q: %v", bad, err)
		}
	}
	if l, err := other.ClaimLaunch(ctx, tok, RunnerClaim{Repos: []string{testRepo}}, 0); errCode(err) != "unauthorized" || l != nil {
		t.Fatalf("token of another workspace: %+v %v", l, err)
	}
	if l, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Repos: []string{testRepo}}, 0); err != nil || l != nil {
		t.Fatalf("claimed a launch of another workspace: %+v %v", l, err)
	}
	queued, _, err := s.QueueLaunch(ctx, task.Code, "")
	if err != nil {
		t.Fatal(err)
	}
	newTok := runnerToken(t, s)
	if _, err := s.ReportLaunch(ctx, tok, queued.ID, LaunchReport{State: "failed"}); errCode(err) != "unauthorized" {
		t.Fatalf("old token after a new one: %v", err)
	}
	if err := s.RevokeRunnerToken(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimLaunch(ctx, newTok, RunnerClaim{Repos: []string{testRepo}}, 0); errCode(err) != "unauthorized" {
		t.Fatalf("revoked token: %v", err)
	}
	if st, err := s.RunnerStatus(ctx); err != nil || st.Configured {
		t.Fatalf("status after revoke: %+v %v", st, err)
	}
}

// An unclaimed launch expires after LaunchQueueTTL, a silent runner's launch fails, and neither blocks a new one;
// the active list of a claim keeps a long Codex turn alive.
func TestLaunchExpiry(t *testing.T) {
	s := newSvc(t)
	task := launchTask(t, s)
	tok := runnerToken(t, s)
	now := time.Now()
	t.Cleanup(func() { launchNow = time.Now })
	at := func(d time.Duration) { launchNow = func() time.Time { return now.Add(d) } }

	first, _, err := s.QueueLaunch(ctx, task.Code, "")
	if err != nil {
		t.Fatal(err)
	}
	at(LaunchQueueTTL + time.Second)
	if got, _ := s.TaskLaunch(ctx, task.Code); got.State != "expired" {
		t.Fatalf("read before any write: %+v", got)
	}
	second, created, err := s.QueueLaunch(ctx, task.Code, "")
	if err != nil || !created || second.ID == first.ID {
		t.Fatalf("expired launch blocked a new one: %+v %v", second, err)
	}
	l, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Repos: []string{testRepo}}, 0)
	if err != nil || l == nil || l.ID != second.ID {
		t.Fatalf("claim: %+v %v", l, err)
	}
	if _, err = s.ReportLaunch(ctx, tok, l.ID, LaunchReport{State: "running", ThreadID: "thr_1"}); err != nil {
		t.Fatal(err)
	}
	at(LaunchQueueTTL + launchSilentTTL)
	if _, err := s.ClaimLaunch(ctx, tok, RunnerClaim{Active: []int64{l.ID}}, 0); err != nil {
		t.Fatal(err)
	}
	at(LaunchQueueTTL + 2*launchSilentTTL)
	if got, _ := s.TaskLaunch(ctx, task.Code); got.State != "running" {
		t.Fatalf("heartbeat did not keep the launch: %+v", got)
	}
	at(LaunchQueueTTL + 3*launchSilentTTL + time.Second)
	if got, _ := s.TaskLaunch(ctx, task.Code); got.State != "failed" || got.Error != store.LaunchSilent {
		t.Fatalf("silent runner: %+v", got)
	}
	if _, err := s.ReportLaunch(ctx, tok, l.ID, LaunchReport{State: "done"}); errCode(err) != "conflict" {
		t.Fatalf("report after failure: %v", err)
	}
}

// A waiting claim returns as soon as a launch is queued.
func TestClaimWaitsForQueue(t *testing.T) {
	s := newSvc(t)
	task := launchTask(t, s)
	tok := runnerToken(t, s)
	got := make(chan *store.Launch, 1)
	go func() {
		l, _ := s.ClaimLaunch(ctx, tok, RunnerClaim{Repos: []string{testRepo}}, 10*time.Second)
		got <- l
	}()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	if _, _, err := s.QueueLaunch(ctx, task.Code, ""); err != nil {
		t.Fatal(err)
	}
	if l := <-got; l == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("claim did not wake: %+v", l)
	}
}
