package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"plandillo/internal/events"
	"plandillo/internal/service"
	"plandillo/internal/store"
	"plandillo/internal/testutil"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func openTestStore(t *testing.T) (*store.Store, error) {
	t.Helper()
	if os.Getenv("PLANDILLO_TEST_POSTGRES_DSN") != "" {
		return store.OpenPostgres(testutil.PostgresDSN(t), 1)
	}
	return store.Open(filepath.Join(t.TempDir(), "t.db"))
}

// caller sends tools/call to h in-process and returns the text result, prefixed "ERR " when the tool failed.
func caller(t *testing.T, h http.Handler) func(tool, args string) string {
	id := 0
	return func(tool, args string) string {
		t.Helper()
		id++
		body := `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", tool, w.Code, w.Body)
		}
		var res struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || len(res.Result.Content) == 0 {
			t.Fatalf("%s: bad response %v %s", tool, err, w.Body)
		}
		if res.Result.IsError {
			return "ERR " + res.Result.Content[0].Text
		}
		return res.Result.Content[0].Text
	}
}

// initialize reports the release the server was built as (service.Version, set by ldflags), not a fixed string.
func TestServerInfoReportsVersion(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	old := service.Version
	service.Version = "v9.8.7"
	t.Cleanup(func() { service.Version = old })
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	Handler(service.New(st, events.NewBus(), time.UTC), time.UTC).ServeHTTP(w, r)
	var res struct {
		Result struct{ ServerInfo struct{ Name, Version string } }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.Result.ServerInfo.Version != "v9.8.7" {
		t.Fatalf("initialize: %d %v %s", w.Code, err, w.Body)
	}
}

// A task in the trash, or in a project in the trash, is not found over MCP; restoring brings it back (PLD-51).
func TestTrashedTasksOverMCP(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	svc := service.New(st, events.NewBus(), time.UTC)
	p, err := svc.CreateProject(ctx, service.ActorDenis, service.ProjectInput{Name: "p", Slug: "p", Key: "TP"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateProject(ctx, service.ActorDenis, service.ProjectInput{Name: "q", Slug: "q", Key: "TQ"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTasks(ctx, service.ActorDenis, []service.NewTask{{Project: "p", Title: "a"}, {Project: "q", Title: "b"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteProject(ctx, service.ActorDenis, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteTasks(ctx, service.ActorDenis, []string{"TQ-01"}); err != nil {
		t.Fatal(err)
	}
	call := caller(t, Handler(svc, time.UTC))
	for _, ref := range []string{"TP-01", "TQ-01"} {
		for tool, args := range map[string]string{
			"get_task":    `{"id":"` + ref + `"}`,
			"update_task": `{"id":"` + ref + `","title":"x"}`,
			"move_tasks":  `{"ids":["` + ref + `"],"status":"todo"}`,
			"add_note":    `{"task_id":"` + ref + `","body_md":"x"}`,
		} {
			if out := call(tool, args); !strings.HasPrefix(out, "ERR not_found:") {
				t.Errorf("%s %s: %s, want not_found", tool, ref, out)
			}
		}
	}
	if _, err := svc.RestoreProject(ctx, service.ActorDenis, p.ID); err != nil {
		t.Fatal(err)
	}
	if out := call("get_task", `{"id":"TP-01"}`); !strings.Contains(out, `"title":"a"`) {
		t.Fatalf("get_task after restore: %s", out)
	}
}

// get_task names the board owner by their profile name, never by the internal actor ID "denis".
func TestGetTaskShowsOwnerProfileName(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	svc := service.New(st, events.NewBus(), time.UTC)
	if _, err := svc.SetProfile(ctx, "Ivan"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateProject(ctx, service.ActorDenis, service.ProjectInput{Name: "p", Slug: "p", Key: "TP"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTasks(ctx, service.ActorDenis, []service.NewTask{{Project: "p", Title: "a"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddNote(ctx, service.ActorDenis, "TP-01", "hi"); err != nil {
		t.Fatal(err)
	}
	out := caller(t, Handler(svc, time.UTC))("get_task", `{"id":"TP-01"}`)
	for _, want := range []string{`"created_by":"Ivan"`, `"author":"Ivan"`, `"actor":"Ivan"`} {
		if !strings.Contains(out, want) {
			t.Errorf("get_task lacks %s: %s", want, out)
		}
	}
	if strings.Contains(out, `"denis"`) {
		t.Errorf("get_task exposes the internal owner ID: %s", out)
	}
}

// Handler panics at startup when a service.MCPTools entry has no registration (or the reverse); this builds
// it and drives the wiki tools through JSON-RPC in-process (httptest recorder, no port).
func TestWikiToolsOverMCP(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := service.New(st, events.NewBus(), time.UTC)
	if _, err := svc.CreateProject(context.Background(), service.ActorDenis, service.ProjectInput{Name: "p", Slug: "p"}); err != nil {
		t.Fatal(err)
	}
	call := caller(t, Handler(svc, time.UTC))

	out := call("write_page", `{"project":"p","title":"Root","body_md":"see [[Kid]] and TRK-99"}`)
	if !strings.Contains(out, `"created":true`) || !strings.Contains(out, `"updated_at":"`) {
		t.Fatalf("write_page: %s", out)
	}
	call("write_page", `{"project":"p","title":"Kid","body_md":"back to [[Root]]","parent":"Root"}`)
	if out = call("append_to_page", `{"project":"p","title":"kid","text":"more"}`); !strings.Contains(out, `"title":"Kid"`) {
		t.Fatalf("append_to_page: %s", out)
	}
	if out = call("list_pages", `{"project":"p"}`); !strings.Contains(out, `"title":"Kid","parent":"Root"`) {
		t.Fatalf("list_pages: %s", out)
	}
	out = call("read_page", `{"project":"p","title":"Kid"}`)
	if !strings.Contains(out, `"body_md":"back to [[Root]]\n\nmore"`) || !strings.Contains(out, `"parent":"Root"`) ||
		!strings.Contains(out, `"backlinks":["Root"]`) || !strings.Contains(out, `"tasks":[]`) {
		t.Fatalf("read_page: %s", out)
	}
	if out = call("read_page", `{"project":"p","title":"Nope"}`); !strings.HasPrefix(out, "ERR not_found:") {
		t.Fatalf("missing page: %s", out)
	}
	if out = call("write_page", `{"project":"p","title":"Kid","body_md":"x","expected_updated_at":"2000-01-01T00:00:00.000Z"}`); !strings.HasPrefix(out, "ERR conflict:") {
		t.Fatalf("stale write: %s", out)
	}
	calls, err := svc.ListMCPCalls(context.Background(), "error", 10)
	if err != nil || len(calls) == 0 || calls[0].ErrorCode == nil || *calls[0].ErrorCode != "conflict" {
		t.Fatalf("logged conflict: %v %+v", err, calls)
	}
	appended, err := svc.ListMCPCalls(context.Background(), "write", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range appended {
		if c.Tool == "append_to_page" && !strings.Contains(c.ArgsSummary, `"title":"kid"`) {
			t.Fatalf("append_to_page summary lost the title: %s", c.ArgsSummary)
		}
	}
	if out = call("write_page", `{"project":"p","title":"Report","body_html":"<p>standalone</p>"}`); !strings.Contains(out, `"created":true`) {
		t.Fatal(out)
	}
	out = call("read_page", `{"project":"p","title":"Report"}`)
	var htmlPage map[string]any
	if err := json.Unmarshal([]byte(out), &htmlPage); err != nil || htmlPage["body_html"] != "<p>standalone</p>" || htmlPage["body_md"] != nil {
		t.Fatal(out, err)
	}
	if out = call("write_page", `{"project":"p","title":"Report","body_md":"","body_html":"both"}`); !strings.HasPrefix(out, "ERR invalid_argument:") {
		t.Fatal(out)
	}
	if out = summarize(json.RawMessage(`{"title":"test","body_html":"private source"}`)); strings.Contains(out, "private source") {
		t.Fatal("HTML source in the call log")
	}

}

func TestResultCodeAndSummarize(t *testing.T) {
	if got := summarize(json.RawMessage(strings.Repeat("x", 4097))); got != "…" {
		t.Fatal("oversized audit arguments", got)
	}

	conflict := &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "conflict: page changed"}}}
	if got := resultCode(conflict, nil); got != "conflict" {
		t.Errorf("resultCode = %q, want conflict", got)
	}
	got := summarize(json.RawMessage(`{"title":"Log","text":"long appended text","body_md":"b"}`))
	if strings.Contains(got, "appended") || strings.Contains(got, `"b"`) || !strings.Contains(got, `"title":"Log"`) {
		t.Errorf("summarize = %s", got)
	}
}

func TestAgentAttributionOverHTTP(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	svc := service.New(st, events.NewBus(), time.UTC)
	if _, err := svc.CreateProject(ctx, service.ActorDenis, service.ProjectInput{Name: "Agents", Key: "AG"}); err != nil {
		t.Fatal(err)
	}
	h := WithEvaluator(svc, time.UTC, runCode)
	call := func(path, client, userAgent, tool string, args any) {
		t.Helper()
		params := map[string]any{"name": tool, "arguments": args}
		if client != "" {
			params["_meta"] = map[string]any{mcp.MetaKeyClientInfo: map[string]string{"name": client, "version": "1"}}
		}
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", path, strings.NewReader(string(body)))
		r.Header.Set("User-Agent", userAgent)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		// Result content has interface elements, so inspect just the error flag.
		var envelope struct {
			Result *struct {
				IsError bool `json:"isError"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); w.Code != 200 || err != nil || envelope.Result == nil || envelope.Result.IsError {
			t.Fatalf("%s: %s", tool, w.Body)
		}
	}
	for i, tc := range []struct{ path, client, userAgent, want string }{
		{"/mcp", "codex-mcp-client", "", "codex"},
		{"/mcp?agent=claude", "proxy", "", "claude"},
		{"/mcp/code", "Gemini CLI", "", "gemini-cli"},
		{"/mcp/code?agent=codex", "", "", "codex"},
		{"/mcp/code?agent=codex-review", "", "", "codex-review"},
		{"/mcp", "", "codex_cli_rs/1.0", "codex"},
		{"/mcp", "", "generic-http/1.0", "mcp"},
		{"/mcp?agent=denis", "", "", "mcp"},
		{"/mcp/code", "Мой агент", "", "мой-агент"},
	} {
		id := fmt.Sprintf("AG-%02d", i+1)
		if strings.HasPrefix(tc.path, "/mcp/code") {
			call(tc.path, tc.client, tc.userAgent, "code", map[string]string{"code": fmt.Sprintf(`await codemode.create_tasks({tasks:[{project:"AG",title:"Test"}]}); await codemode.add_note({task_id:%q,body_md:"hello"});`, id)})
		} else {
			call(tc.path, tc.client, tc.userAgent, "create_tasks", map[string]any{"tasks": []map[string]string{{"project": "AG", "title": "Test"}}})
			call(tc.path, tc.client, tc.userAgent, "add_note", map[string]string{"task_id": id, "body_md": "hello"})
		}
		d, err := svc.GetTask(ctx, id, 20)
		if err != nil {
			t.Fatal(err)
		}
		if d.CreatedBy != tc.want || len(d.Notes) != 1 || d.Notes[0].Author != tc.want || len(d.Activity) != 2 {
			t.Fatalf("%s %q: creator=%s, notes=%v, activity=%v, want %s", tc.path, tc.client, d.CreatedBy, d.Notes, d.Activity, tc.want)
		}
		for _, a := range d.Activity {
			if a.Actor != tc.want {
				t.Fatalf("history actor %q, want %q", a.Actor, tc.want)
			}
		}
		n := 2
		if strings.HasPrefix(tc.path, "/mcp/code") {
			n++
		}
		calls, err := svc.ListMCPCalls(ctx, "all", n)
		if err != nil || len(calls) != n {
			t.Fatalf("calls: %v, %v", calls, err)
		}
		for _, c := range calls {
			if c.Actor != tc.want {
				t.Fatalf("%s logged as %q, want %q", c.Tool, c.Actor, tc.want)
			}
		}
	}
}

// create_project takes the repository link and list_projects shows it, so an agent can match a project to its code.
func TestProjectRepoOverMCP(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	call := caller(t, Handler(service.New(st, events.NewBus(), time.UTC), time.UTC))
	if out := call("create_project", `{"name":"Code","key":"CD","repo":"acme/app"}`); !strings.Contains(out, `"repo":"https://github.com/acme/app"`) {
		t.Fatalf("create_project: %s", out)
	}
	if out := call("create_project", `{"name":"Bad","repo":"https://user:pw@github.com/a/b"}`); !strings.HasPrefix(out, "ERR ") {
		t.Fatalf("a repo with credentials was accepted: %s", out)
	}
	if out := call("list_projects", `{}`); !strings.Contains(out, `"repo":"https://github.com/acme/app"`) {
		t.Fatalf("list_projects: %s", out)
	}
}

// An agent sees each project's statuses and can replace them, moving the tasks of a deleted one (PLD-184).
func TestStatusesOverMCP(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	call := caller(t, Handler(service.New(st, events.NewBus(), time.UTC), time.UTC))
	call("create_project", `{"name":"Tool","key":"CL"}`)
	call("create_tasks", `{"tasks":[{"project":"CL","title":"a","status":"doing"}]}`)
	if out := call("list_projects", `{}`); !strings.Contains(out, `{"key":"doing","name":"В работе","category":"doing"}`) {
		t.Fatalf("list_projects: %s", out)
	}
	list := `[{"key":"backlog"},{"key":"internal","name":"Internal build","category":"doing"},{"key":"done","name":"Shipped"}]`
	if out := call("set_statuses", `{"project":"CL","statuses":`+list+`}`); !strings.HasPrefix(out, "ERR status_in_use") {
		t.Fatalf("delete without move_to: %s", out)
	}
	out := call("set_statuses", `{"project":"CL","statuses":`+list+`,"move_to":{"doing":"internal","todo":"backlog"}}`)
	if out != `[{"key":"backlog","name":"Бэклог","category":"todo"},{"key":"internal","name":"Internal build","category":"doing"},{"key":"done","name":"Shipped","category":"done"}]` {
		t.Fatalf("set_statuses: %s", out)
	}
	if out := call("get_task", `{"id":"CL-01"}`); !strings.Contains(out, `"status":"internal"`) {
		t.Fatalf("task not moved: %s", out)
	}
}

// Proxies close a connection that stays silent (Cloudflare after about two minutes), so an open
// subscriptions/listen stream gets a ping between events (PLD-221).
func TestListenStreamIsKeptAlive(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := Handler(service.New(st, events.NewBus(), time.UTC), time.UTC)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		body := `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},"_meta":{` +
			`"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"t","version":"0"},"io.modelcontextprotocol/clientCapabilities":{}}}}`
		r := httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		r.Header.Set("Mcp-Method", "subscriptions/listen")
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { defer close(done); h.ServeHTTP(w, r) }()
		time.Sleep(time.Minute)
		synctest.Wait()
		ack, pings, _ := strings.Cut(w.Body.String(), "\n\n")
		if w.Code != http.StatusOK || !strings.Contains(ack, "acknowledged") || pings != ": ping\n\n: ping\n\n" {
			t.Errorf("a minute of an idle stream: HTTP %d %q", w.Code, w.Body)
		}
		cancel()
		<-done
		sent := w.Body.Len()
		time.Sleep(time.Minute)
		if w.Body.Len() != sent {
			t.Error("the closed stream was written to")
		}
	})
}
