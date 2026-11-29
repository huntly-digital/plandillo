package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"plandillo/internal/events"
	"plandillo/internal/service"
)

// A read-only agent finds the screenshot in get_task and gets the image itself from read_image, also in Code Mode.
func TestReadOnlyAgentReadsTaskImage(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	svc := service.New(st, events.NewBus(), time.UTC)
	if _, err := svc.CreateProject(ctx, service.ActorDenis, service.ProjectInput{Name: "p", Key: "PP", Slug: "p"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTasks(ctx, service.ActorDenis, []service.NewTask{{Project: "p", Title: "bug", Area: "issue"}}); err != nil {
		t.Fatal(err)
	}
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	m, err := svc.AddTaskImage(ctx, service.ActorDenis, "PP-01", shot.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	ro := service.ModeReadOnly
	if _, err := svc.UpdateMCPSettings(ctx, service.MCPSettingsPatch{AccessMode: &ro}); err != nil {
		t.Fatal(err)
	}
	h := WithEvaluator(svc, time.UTC, runCode)
	call := func(path, tool, args string) (out struct {
		IsError bool `json:"isError"`
		Content []struct{ Type, Text, Data, MimeType string }
	}) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var res struct{ Result json.RawMessage }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || json.Unmarshal(res.Result, &out) != nil || out.IsError {
			t.Fatalf("%s %s: HTTP %d %s", path, tool, w.Code, w.Body)
		}
		return out
	}
	id := strconv.FormatInt(m.ID, 10)
	if got := call("/mcp", "get_task", `{"id":"PP-01"}`); !strings.Contains(got.Content[0].Text, `"images":[{"id":`+id+`,"type":"image/png","bytes":`) {
		t.Fatalf("get_task: %s", got.Content[0].Text)
	}
	want := shot.Bytes()
	check := func(where string, c []struct{ Type, Text, Data, MimeType string }) {
		t.Helper()
		last := c[len(c)-1]
		if last.Type != "image" || last.MimeType != "image/png" || last.Data != base64(want) {
			t.Fatalf("%s: %+v", where, c)
		}
	}
	got := call("/mcp", "read_image", `{"id":`+id+`}`)
	if got.Content[0].Text != `{"id":`+id+`,"type":"image/png","bytes":`+strconv.Itoa(len(want))+`}` {
		t.Fatalf("read_image header: %s", got.Content[0].Text)
	}
	check("read_image", got.Content)
	code, _ := json.Marshal(map[string]string{"code": `const m = await codemode.read_image({ id: ` + id + ` }); return m.type`})
	got = call("/mcp/code", "code", string(code))
	if got.Content[0].Text != `{"result":"image/png"}` {
		t.Fatalf("code result: %s", got.Content[0].Text)
	}
	check("code mode", got.Content)
}

func base64(b []byte) string { s, _ := json.Marshal(b); return strings.Trim(string(s), `"`) }
