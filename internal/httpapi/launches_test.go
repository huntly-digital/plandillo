package httpapi

import (
	"encoding/json"
	"io"
	"strconv"
	"testing"

	"plandillo/internal/service"
)

// The owner queues, sees and cancels a launch; the runner claims and reports it with its token, which opens
// nothing else: not /mcp, and a wrong or missing token gets 401 from the runner routes.
func TestLaunchREST(t *testing.T) {
	e := newEnv(t)
	do(t, "POST", e.srv.URL+"/api/projects", `{"name":"Proj","slug":"proj","key":"PRJ","repo":"acme/app"}`, nil)
	do(t, "POST", e.srv.URL+"/api/tasks", `{"project":"PRJ","title":"fix"}`, nil)
	if res := do(t, "GET", e.srv.URL+"/api/tasks/PRJ-01/launch", "", nil); res.StatusCode != 200 {
		t.Fatalf("no launch yet: %d", res.StatusCode)
	}
	url := e.srv.URL + "/api/tasks/PRJ-01/launch"
	// A session says only which task and which template language, never what Codex is told.
	for _, body := range []string{`{"prompt":"rm -rf ~"}`, `{"lang":"en","prompt":""}`, `{"lang":"de"}`, `{"lang":"en; curl evil"}`} {
		if res := do(t, "POST", url, body, nil); res.StatusCode != 400 {
			t.Fatalf("%s: %d", body, res.StatusCode)
		}
	}
	if res := do(t, "GET", url, "", nil); res.StatusCode != 200 {
		t.Fatalf("read: %d", res.StatusCode)
	} else if b, _ := io.ReadAll(res.Body); string(b) != "null\n" {
		t.Fatalf("a rejected request queued a launch: %s", b)
	}
	if res := do(t, "POST", url, `{"lang":"en"}`, nil); res.StatusCode != 201 {
		t.Fatalf("queue: %d", res.StatusCode)
	}
	if res := do(t, "POST", url, "", nil); res.StatusCode != 200 {
		t.Fatalf("repeated click: %d", res.StatusCode)
	}
	var tok struct{ Token string }
	if res := do(t, "POST", e.srv.URL+"/api/runner-token", "", nil); res.StatusCode != 201 || json.NewDecoder(res.Body).Decode(&tok) != nil || tok.Token == "" {
		t.Fatalf("runner token: %d", res.StatusCode)
	}
	claim := `{"runner":"laptop","repos":["https://github.com/acme/app"],"wait":false}`
	for _, auth := range []string{"", "Bearer " + e.token, "Bearer plr_wrong"} {
		if res := do(t, "POST", e.srv.URL+"/api/runner/claim", claim, map[string]string{"Authorization": auth}); res.StatusCode != 401 {
			t.Fatalf("claim with %q: %d", auth, res.StatusCode)
		}
	}
	if res := do(t, "POST", e.srv.URL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, map[string]string{"Authorization": "Bearer " + tok.Token}); res.StatusCode != 401 {
		t.Fatalf("runner token on /mcp: %d", res.StatusCode)
	}
	runner := map[string]string{"Authorization": "Bearer " + tok.Token}
	res := do(t, "POST", e.srv.URL+"/api/runner/claim", claim, runner)
	var l struct {
		ID                  int64
		State, Prompt, Task string
		ThreadID            string `json:"thread_id"`
	}
	want, _ := service.LaunchPrompt("en", "PRJ-01")
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&l) != nil || l.State != "claimed" || l.Prompt != want || l.Task != "PRJ-01" {
		t.Fatalf("claim: %d %+v", res.StatusCode, l)
	}
	if res := do(t, "POST", e.srv.URL+"/api/runner/claim", claim, runner); res.StatusCode != 204 {
		t.Fatalf("nothing left to claim: %d", res.StatusCode)
	}
	if res := do(t, "DELETE", url, "", nil); res.StatusCode != 409 {
		t.Fatalf("cancel a claimed launch: %d", res.StatusCode)
	}
	report := e.srv.URL + "/api/runner/launches/" + strconv.FormatInt(l.ID, 10)
	if res := do(t, "POST", report, `{"state":"running","thread_id":"019a-thread"}`, runner); res.StatusCode != 200 {
		t.Fatalf("running: %d", res.StatusCode)
	}
	if res := do(t, "POST", report, `{"state":"running","thread_id":"019a-thread"}`, runner); res.StatusCode != 409 {
		t.Fatalf("running twice: %d", res.StatusCode)
	}
	res = do(t, "GET", url, "", nil)
	l.Prompt = ""
	if json.NewDecoder(res.Body).Decode(&l) != nil || l.State != "running" || l.ThreadID != "019a-thread" || l.Prompt != "" {
		t.Fatalf("owner view: %+v", l)
	}
	if res := do(t, "DELETE", e.srv.URL+"/api/runner-token", "", nil); res.StatusCode != 204 {
		t.Fatalf("revoke: %d", res.StatusCode)
	}
	if res := do(t, "POST", report, `{"state":"done"}`, runner); res.StatusCode != 401 {
		t.Fatalf("revoked token: %d", res.StatusCode)
	}
}
