package desktop

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func post(h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOpenAcceptsOnlyWebAddresses(t *testing.T) {
	var opened []string
	h := (&App{OpenURL: func(u string) error { opened = append(opened, u); return nil }}).Handler()
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"url":"https://plandillo.dev/docs?x=1#top"}`, 204},
		{`{"url":"http://127.0.0.1:7777/"}`, 204},
		{`{"url":"file:///etc/hosts"}`, 400},
		{`{"url":"javascript:alert(1)"}`, 400},
		{`{"url":"https://user:pw@example.com/"}`, 400},
		{`{"url":"/relative"}`, 400},
		{`{"url":""}`, 400},
		{`not json`, 400},
	} {
		if rec := post(h, "/open", tc.body); rec.Code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.body, rec.Code, rec.Body, tc.want)
		}
	}
	if len(opened) != 2 || opened[0] != "https://plandillo.dev/docs?x=1#top" || opened[1] != "http://127.0.0.1:7777/" {
		t.Fatalf("opened %q", opened)
	}
	if rec := post((&App{}).Handler(), "/open", `{"url":"https://plandillo.dev/"}`); rec.Code != 404 {
		t.Fatalf("without OpenURL: %d, want 404", rec.Code)
	}
}

func TestOpenReportsThePlatformError(t *testing.T) {
	h := (&App{OpenURL: func(string) error { return errors.New("no browser") }}).Handler()
	rec := post(h, "/open", `{"url":"https://plandillo.dev/"}`)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"no browser"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestAutostartRoundTrip(t *testing.T) {
	on := false
	app := &App{Version: "1.2.3", Autostart: func() bool { return on }, SetAutostart: func(v bool) error { on = v; return nil }}
	h := app.Handler()
	if rec := post(h, "/autostart", `{"enabled":true}`); rec.Code != 204 || !on {
		t.Fatalf("enable: %d on=%v", rec.Code, on)
	}
	b, _ := json.Marshal(app.Info())
	if string(b) != `{"version":"1.2.3","autostart":true}` {
		t.Fatalf("info %s", b)
	}
	if rec := post(h, "/autostart", `{"enabled":false}`); rec.Code != 204 || on {
		t.Fatalf("disable: %d on=%v", rec.Code, on)
	}
	b, _ = json.Marshal((&App{Version: "1.2.3"}).Info())
	if string(b) != `{"version":"1.2.3"}` {
		t.Fatalf("info without autostart %s", b)
	}
	if rec := post((&App{}).Handler(), "/autostart", `{"enabled":true}`); rec.Code != 404 {
		t.Fatalf("without SetAutostart: %d, want 404", rec.Code)
	}
}
