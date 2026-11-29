package selfhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The runner token picks its own workspace without a session and opens nothing but /api/runner/*.
func TestRunnerTokenRoutesToItsWorkspace(t *testing.T) {
	s := sharedServer(t)
	alice, aliceSpace := s.addUser("alice")
	bob, bobSpace := s.addUser("bob")
	token := map[string]string{}
	for _, sp := range []struct {
		name string
		id   int64
		c    *http.Cookie
	}{{"alice", aliceSpace.ID, alice}, {"bob", bobSpace.ID, bob}} {
		name, c := sp.name, sp.c
		base := fmt.Sprintf("/api/workspaces/%d", sp.id)
		if res := s.do("POST", base+"/projects", `{"name":"App","key":"APP","repo":"acme/app"}`, c, nil); res.Code != 201 {
			t.Fatalf("%s project: %d %s", name, res.Code, res.Body)
		}
		if res := s.do("POST", base+"/tasks", `{"project":"APP","title":"fix"}`, c, nil); res.Code != 201 {
			t.Fatalf("%s task: %d %s", name, res.Code, res.Body)
		}
		lang := map[string]string{"alice": "en", "bob": "uk"}[name]
		if res := s.do("POST", base+"/tasks/APP-01/launch", fmt.Sprintf(`{"lang":%q}`, lang), c, nil); res.Code != 201 {
			t.Fatalf("%s launch: %d %s", name, res.Code, res.Body)
		}
		res := s.do("POST", base+"/runner-token", "", c, nil)
		var out struct{ Token string }
		if res.Code != 201 || json.Unmarshal(res.Body.Bytes(), &out) != nil || !strings.HasPrefix(out.Token, "plr_") {
			t.Fatalf("%s runner token: %d %s", name, res.Code, res.Body)
		}
		token[name] = out.Token
	}
	claim := `{"repos":["https://github.com/acme/app"],"wait":false}`
	res := s.do("POST", "/api/runner/claim", claim, nil, map[string]string{"Authorization": "Bearer " + token["alice"]})
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"prompt":"Take Plandillo task APP-01 into work.`) {
		t.Fatalf("alice's runner: %d %s", res.Code, res.Body)
	}
	if res := s.do("POST", "/api/runner/claim", claim, nil, map[string]string{"Authorization": "Bearer " + token["alice"]}); res.Code != 204 {
		t.Fatalf("alice's runner reached bob's launch: %d %s", res.Code, res.Body)
	}
	for _, bad := range []string{"", "Bearer plr_unknown", "Bearer dkt_x"} {
		if res := s.do("POST", "/api/runner/claim", claim, nil, map[string]string{"Authorization": bad}); res.Code != 401 {
			t.Fatalf("claim with %q: %d", bad, res.Code)
		}
	}
	runner := map[string]string{"Authorization": "Bearer " + token["bob"]}
	for _, path := range []string{"/api/projects", "/api/tasks/APP-01", "/api/runner-token"} {
		if res := s.do("GET", path, "", nil, runner); res.Code != 401 {
			t.Fatalf("runner token opened %s: %d", path, res.Code)
		}
	}
	if res := s.do("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil, runner); res.Code != 401 {
		t.Fatalf("runner token on /mcp: %d", res.Code)
	}
}
