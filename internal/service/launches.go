package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"plandillo/internal/store"
)

// "Run in Codex": the owner queues a launch for a task of a project with a repository; a runner on the owner's
// computer (plandillo-cli runner) claims it with the runner token, starts a Codex thread in its checkout and
// reports the thread. The board never connects to the computer: the runner asks.

const (
	ActorRunner = "runner"

	LaunchQueueTTL  = 15 * time.Minute // a queued launch no runner claims expires
	launchSilentTTL = 2 * time.Minute  // a claimed or running launch the runner stops reporting fails
	// LaunchWait is how long a runner's claim waits for a launch; the runner reports its open launches on every claim.
	LaunchWait = 25 * time.Second

	settingRunnerDigest  = "runner_token_digest"
	settingRunnerCreated = "runner_token_created_at"
	settingRunnerSeen    = "runner_seen_at"

	runnerPrefix = "plr_"
)

var (
	launchNow  = time.Now // tests move the clock to expire launches
	openLaunch = []string{"queued", "claimed", "running"}
	threadIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

func errRunnerToken() error {
	return &Error{Code: "unauthorized", Message: "invalid runner token: create a new one in Settings → Codex runner"}
}

func launchCutoffs(now time.Time) (at, queuedBefore, silentBefore string) {
	f := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	return f(now), f(now.Add(-LaunchQueueTTL)), f(now.Add(-launchSilentTTL))
}

// launchView shows a launch as the next write will leave it: ExpireLaunches with the same cutoffs.
func launchView(l store.Launch, now time.Time) store.Launch {
	_, queued, silent := launchCutoffs(now)
	switch {
	case l.State == "queued" && l.CreatedAt < queued:
		l.State, l.Error = "expired", store.LaunchExpired
	case (l.State == "claimed" || l.State == "running") && l.UpdatedAt < silent:
		l.State, l.Error = "failed", store.LaunchSilent
	}
	return l
}

func expireLaunches(tx *store.Tx) (string, error) {
	at, queued, silent := launchCutoffs(launchNow())
	return at, tx.ExpireLaunches(at, queued, silent)
}

// TaskLaunch is the newest launch of a task, or nil. The prompt stays with the runner.
func (s *Service) TaskLaunch(ctx context.Context, ref string) (out *store.Launch, err error) {
	err = s.read(ctx, func(tx *store.Tx) error {
		t, err := liveTask(tx, ref)
		if err != nil {
			return err
		}
		l, err := tx.LatestLaunch(t.ID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		l = launchView(l, launchNow())
		l.Prompt = ""
		out = &l
		return nil
	})
	return
}

// launchPrompts are the only first messages a launch sends, by interface language. The runner gives them to Codex
// with approvals off, so nothing a client sends goes in: only the task code the board resolved. Codex reads the task
// itself through MCP. Keep the meaning in step with codexPrompt in web/src/codex.tsx ("Open in Codex").
var launchPrompts = map[string]string{
	"ru": "Возьми в работу задачу %[1]s из Plandillo. Прочитай именно её через Plandillo MCP: get_task с id %[1]s. Работай по skill plandillo и, начиная работу, переведи задачу в активный статус через move_tasks (обычно doing).",
	"en": "Take Plandillo task %[1]s into work. Read exactly this task through the Plandillo MCP: get_task with id %[1]s. Follow the plandillo skill and, when you start, move the task to the active status with move_tasks (normally doing).",
	"uk": "Візьми в роботу задачу %[1]s з Plandillo. Прочитай саме її через Plandillo MCP: get_task з id %[1]s. Працюй за skill plandillo і, починаючи роботу, переведи задачу в активний статус через move_tasks (зазвичай doing).",
}

// LaunchPrompt is the first message of a launch for task code in lang ("" means ru).
func LaunchPrompt(lang, code string) (string, error) {
	if lang == "" {
		lang = "ru"
	}
	tmpl, ok := launchPrompts[lang]
	if !ok {
		return "", invalid("lang must be one of ru, en, uk")
	}
	return fmt.Sprintf(tmpl, code), nil
}

// QueueLaunch asks the runner to start Codex for a task; the first message is LaunchPrompt in lang. While a launch
// of the task is open it is returned instead (created false), so a repeated click does not start a second thread.
func (s *Service) QueueLaunch(ctx context.Context, ref, lang string) (l store.Launch, created bool, err error) {
	if _, err = LaunchPrompt(lang, ""); err != nil {
		return l, false, err
	}
	err = s.write(ctx, ActorDenis, func(o *op) error {
		t, err := liveTask(o.tx, ref)
		if err != nil {
			return err
		}
		p, err := o.tx.GetProject(t.ProjectID)
		if err != nil {
			return err
		}
		if p.Repo == "" {
			return invalid("project %s has no repository: set it in Project settings → General", p.Key)
		}
		at, err := expireLaunches(o.tx)
		if err != nil {
			return err
		}
		if l, err = o.tx.LatestLaunch(t.ID); err == nil && contains(openLaunch, l.State) {
			return nil
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		prompt, err := LaunchPrompt(lang, t.Code)
		if err != nil {
			return err
		}
		l = store.Launch{TaskID: t.ID, Repo: p.Repo, Prompt: prompt, State: "queued", CreatedAt: at, UpdatedAt: at}
		if err = o.tx.InsertLaunch(&l); err != nil {
			return err
		}
		created = true
		o.emit("launch_changed", t.ID, t.ProjectID)
		l, err = o.tx.GetLaunch(l.ID)
		return err
	})
	if created {
		s.wakeRunners()
	}
	l.Prompt = ""
	return l, created, err
}

// CancelLaunch cancels the task's launch while no runner has claimed it.
func (s *Service) CancelLaunch(ctx context.Context, ref string) (l store.Launch, err error) {
	err = s.write(ctx, ActorDenis, func(o *op) error {
		t, err := liveTask(o.tx, ref)
		if err != nil {
			return err
		}
		at, err := expireLaunches(o.tx)
		if err != nil {
			return err
		}
		if l, err = o.tx.LatestLaunch(t.ID); err != nil {
			return err
		}
		l.State, l.UpdatedAt = "cancelled", at
		ok, err := o.tx.UpdateLaunch(l, "queued")
		if err != nil {
			return err
		}
		if !ok {
			return conflict("the launch of %s is no longer queued; a runner has taken it or it has ended", t.Code)
		}
		o.emit("launch_changed", t.ID, t.ProjectID)
		return nil
	})
	l.Prompt = ""
	return l, err
}

// RunnerStatus says whether a runner token exists and when a runner last asked for work.
type RunnerStatus struct {
	Configured bool   `json:"configured"`
	CreatedAt  string `json:"created_at,omitempty"`
	SeenAt     string `json:"seen_at,omitempty"`
}

func (s *Service) RunnerStatus(ctx context.Context) (st RunnerStatus, err error) {
	err = s.read(ctx, func(tx *store.Tx) error {
		if _, st.Configured, err = tx.Setting(settingRunnerDigest); err != nil {
			return err
		}
		if st.Configured {
			if st.CreatedAt, _, err = tx.Setting(settingRunnerCreated); err != nil {
				return err
			}
			st.SeenAt, _, err = tx.Setting(settingRunnerSeen)
		}
		return err
	})
	return
}

// CreateRunnerToken replaces the runner token and returns the new one; only its digest is kept, so it is shown once.
func (s *Service) CreateRunnerToken(ctx context.Context) (token string, err error) {
	token = runnerPrefix + rand.Text()
	err = s.write(ctx, ActorDenis, func(o *op) error {
		o.emit("settings_changed", 0, 0)
		if err := o.tx.DeleteSetting(settingRunnerSeen); err != nil {
			return err
		}
		if err := o.tx.SetSetting(settingRunnerCreated, nowTS()); err != nil {
			return err
		}
		return o.tx.SetSetting(settingRunnerDigest, runnerDigest(token))
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// RevokeRunnerToken switches the runner off until a new token is created.
func (s *Service) RevokeRunnerToken(ctx context.Context) error {
	return s.write(ctx, ActorDenis, func(o *op) error {
		o.emit("settings_changed", 0, 0)
		for _, k := range []string{settingRunnerDigest, settingRunnerCreated, settingRunnerSeen} {
			if err := o.tx.DeleteSetting(k); err != nil {
				return err
			}
		}
		return nil
	})
}

func runnerDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// checkRunner admits a runner call; it runs inside the call's transaction, so a revoked token stops at once.
func checkRunner(tx *store.Tx, token string) error {
	want, ok, err := tx.Setting(settingRunnerDigest)
	if err != nil {
		return err
	}
	if !ok || !strings.HasPrefix(token, runnerPrefix) || subtle.ConstantTimeCompare([]byte(runnerDigest(token)), []byte(want)) != 1 {
		return errRunnerToken()
	}
	return nil
}

// RunnerClaim is what a runner asks with: its name, the repositories it has a checkout of and the launches it
// still works on.
type RunnerClaim struct {
	Runner string   `json:"runner"`
	Repos  []string `json:"repos"`
	Active []int64  `json:"active"`
}

// ClaimLaunch gives the runner the oldest queued launch of one of its repositories, waiting up to wait for one.
// It returns nil when there is none. The returned launch carries the prompt.
func (s *Service) ClaimLaunch(ctx context.Context, token string, in RunnerClaim, wait time.Duration) (*store.Launch, error) {
	in.Runner = strings.TrimSpace(in.Runner)
	if in.Runner == "" {
		in.Runner = ActorRunner
	}
	// The token first: a caller without one learns nothing about what a valid claim looks like.
	if err := s.read(ctx, func(tx *store.Tx) error { return checkRunner(tx, token) }); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(in.Runner) > 64 || len(in.Repos) > 100 || len(in.Active) > 100 {
		return nil, invalid("runner must be up to 64 characters, repos and active up to 100 entries")
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		queued := s.launchSignal() // taken before the claim, so a launch queued meanwhile wakes this wait
		l, err := s.claimOnce(ctx, token, in)
		if err != nil || l != nil || wait <= 0 {
			return l, err
		}
		select {
		case <-queued:
		case <-deadline.C:
			return nil, nil
		case <-ctx.Done():
			return nil, nil
		}
	}
}

func (s *Service) claimOnce(ctx context.Context, token string, in RunnerClaim) (out *store.Launch, err error) {
	err = s.write(ctx, ActorRunner, func(o *op) error {
		if err := checkRunner(o.tx, token); err != nil {
			return err
		}
		at, err := expireLaunches(o.tx)
		if err != nil {
			return err
		}
		if err = o.tx.SetSetting(settingRunnerSeen, at); err != nil {
			return err
		}
		for _, id := range in.Active {
			if err = o.tx.TouchLaunch(id, at); err != nil {
				return err
			}
		}
		if len(in.Repos) == 0 {
			return nil
		}
		l, err := o.tx.NextQueuedLaunch(in.Repos)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		l.State, l.Runner, l.UpdatedAt = "claimed", in.Runner, at
		if ok, err := o.tx.UpdateLaunch(l, "queued"); err != nil || !ok {
			return err // !ok: another runner took it first
		}
		t, err := o.tx.GetTask(l.TaskID)
		if err != nil {
			return err
		}
		o.emit("launch_changed", t.ID, t.ProjectID)
		out = &l
		return nil
	})
	return
}

// LaunchReport is a runner's progress: running with the Codex thread ID, then done or failed with an error.
type LaunchReport struct {
	State    string `json:"state"`
	ThreadID string `json:"thread_id"`
	Error    string `json:"error"`
}

// ReportLaunch moves a launch the runner claimed: claimed → running (with thread_id) → done, or to failed.
func (s *Service) ReportLaunch(ctx context.Context, token string, id int64, in LaunchReport) (l store.Launch, err error) {
	var from []string
	switch in.State {
	case "running":
		if !threadIDRe.MatchString(in.ThreadID) {
			return l, invalid("running needs thread_id: the Codex thread ID, up to 128 letters, digits, - or _")
		}
		from = []string{"claimed"}
	case "done":
		from = []string{"running"}
	case "failed":
		from = []string{"claimed", "running"}
	default:
		return l, invalid("state must be one of running, done, failed")
	}
	if len(in.Error) > 500 {
		in.Error = strings.ToValidUTF8(in.Error[:500], "")
	}
	err = s.write(ctx, ActorRunner, func(o *op) error {
		if err := checkRunner(o.tx, token); err != nil {
			return err
		}
		at, err := expireLaunches(o.tx)
		if err != nil {
			return err
		}
		if l, err = o.tx.GetLaunch(id); err != nil {
			return err
		}
		old := l.State
		l.State, l.UpdatedAt = in.State, at
		if in.ThreadID != "" {
			l.ThreadID = in.ThreadID
		}
		if in.State == "failed" {
			l.Error = strings.TrimSpace(in.Error)
		}
		ok, err := o.tx.UpdateLaunch(l, from...)
		if err != nil {
			return err
		}
		if !ok {
			return conflict("launch %d is %s, it cannot become %s", id, old, in.State)
		}
		t, err := o.tx.GetTask(l.TaskID)
		if err != nil {
			return err
		}
		o.emit("launch_changed", t.ID, t.ProjectID)
		return nil
	})
	return l, err
}

// launchSignal is closed when the next launch is queued, so a waiting runner claims it at once.
func (s *Service) launchSignal() <-chan struct{} {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.launchWake == nil {
		s.launchWake = make(chan struct{})
	}
	return s.launchWake
}

func (s *Service) wakeRunners() {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.launchWake != nil {
		close(s.launchWake)
		s.launchWake = nil
	}
}
