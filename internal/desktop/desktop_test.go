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

func TestConnectMapsTheErrorKind(t *testing.T) {
	var got string
	var fail error
	app := &App{Connect: func(u string) error { got = u; return fail }}
	h := app.Handler()
	if rec := post(h, "/connect", `{"url":"https://plan.example.com"}`); rec.Code != 204 || got != "https://plan.example.com" {
		t.Fatalf("ok: %d %q", rec.Code, got)
	}
	fail = BadAddress("use https")
	if rec := post(h, "/connect", `{"url":"http://plan.example.com"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), `"use https"`) {
		t.Fatalf("bad address: %d %s", rec.Code, rec.Body)
	}
	fail = errors.New("window gone")
	if rec := post(h, "/connect", `{"url":"https://plan.example.com"}`); rec.Code != 500 {
		t.Fatalf("other error: %d %s", rec.Code, rec.Body)
	}
	if rec := post((&App{}).Handler(), "/connect", `{"url":"https://plan.example.com"}`); rec.Code != 404 {
		t.Fatalf("without Connect: %d, want 404", rec.Code)
	}
}

func TestNotificationsRoundTripAndMorningFormat(t *testing.T) {
	enabled, morning := true, ""
	app := &App{Version: "1", Notifications: func() (bool, string) { return enabled, morning },
		SetNotifications: func(e bool, m string) error { enabled, morning = e, m; return nil }}
	h := app.Handler()
	if rec := post(h, "/notifications", `{"enabled":false,"morning":"09:30"}`); rec.Code != 204 || enabled || morning != "09:30" {
		t.Fatalf("set: %d enabled=%v morning=%q", rec.Code, enabled, morning)
	}
	b, _ := json.Marshal(app.Info())
	if string(b) != `{"version":"1","notifications":{"enabled":false,"morning":"09:30"}}` {
		t.Fatalf("info %s", b)
	}
	for _, bad := range []string{"9am", "24:00", "09:60", "0930"} {
		if rec := post(h, "/notifications", `{"enabled":true,"morning":"`+bad+`"}`); rec.Code != 400 {
			t.Errorf("%q accepted: %d", bad, rec.Code)
		}
	}
	if rec := post(h, "/notifications", `{"enabled":true,"morning":""}`); rec.Code != 204 || !enabled || morning != "" {
		t.Fatalf("clear morning: %d enabled=%v morning=%q", rec.Code, enabled, morning)
	}
	if rec := post((&App{}).Handler(), "/notifications", `{"enabled":true}`); rec.Code != 404 {
		t.Fatalf("without SetNotifications: %d, want 404", rec.Code)
	}
	// A refusal the user can act on reaches the page as its text, not as a server failure.
	app.SetNotifications = func(bool, string) error {
		return Refused("notifications are turned off for Plandillo in the system settings")
	}
	if rec := post(h, "/notifications", `{"enabled":true,"morning":""}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "turned off for Plandillo") {
		t.Fatalf("refused: %d %s", rec.Code, rec.Body)
	}
}
