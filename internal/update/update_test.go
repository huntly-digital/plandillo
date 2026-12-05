package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewSkipsBuildsThatAreNotReleases(t *testing.T) {
	for _, v := range []string{"dev", "main", "sha-0123abc", "1.0", ""} {
		if New(v) != nil {
			t.Errorf("New(%q) checks for updates; a non-release build cannot be compared", v)
		}
	}
	if New("1.0.3") == nil || New("v1.1.0-rc.1") == nil {
		t.Fatal("release builds must check for updates")
	}
	if (*Checker)(nil).Available() != nil {
		t.Fatal("a nil checker reports an update")
	}
}

func TestCheck(t *testing.T) {
	var body, agent string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.Header.Get("User-Agent")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	page := `"html_url":"https://github.com/huntly-digital/plandillo/releases/tag/`

	cases := []struct {
		current, body string
		want          string // version offered, "" for none
	}{
		{"1.0.3", `{"tag_name":"v1.0.4",` + page + `v1.0.4"}`, "1.0.4"},
		{"1.0.3", `{"tag_name":"v1.0.3",` + page + `v1.0.3"}`, ""},
		{"1.2.0", `{"tag_name":"v1.10.0",` + page + `v1.10.0"}`, "1.10.0"}, // numbers, not strings
		{"1.10.0", `{"tag_name":"v1.9.9",` + page + `v1.9.9"}`, ""},
		{"1.1.0-rc.1", `{"tag_name":"v1.1.0",` + page + `v1.1.0"}`, "1.1.0"},
		{"1.0.3", `{"tag_name":"v1.1.0-rc.1","prerelease":true,` + page + `v1.1.0-rc.1"}`, ""},
		{"1.0.3", `{"tag_name":"v2.0.0","html_url":"https://example.com/phish"}`, ""},
		{"1.0.3", `{"tag_name":"latest",` + page + `latest"}`, ""},
	}
	for _, tc := range cases {
		c := New(tc.current)
		c.url = srv.URL
		body = tc.body
		if err := c.check(context.Background()); err != nil {
			t.Fatalf("%s vs %s: %v", tc.current, tc.body, err)
		}
		got := ""
		if r := c.Available(); r != nil {
			got = r.Version
		}
		if got != tc.want {
			t.Errorf("running %s, latest %s: offered %q, want %q", tc.current, tc.body, got, tc.want)
		}
	}
	if agent != "Plandillo/1.0.3" {
		t.Errorf("User-Agent %q: the request must carry only the running version", agent)
	}

	// A found update goes away once the server runs it, and a failed check keeps the last answer.
	c := New("1.0.3")
	c.url = srv.URL
	body = `{"tag_name":"v1.0.4",` + page + `v1.0.4"}`
	_ = c.check(context.Background())
	status = http.StatusForbidden
	if err := c.check(context.Background()); err == nil || c.Available() == nil {
		t.Fatalf("rate-limited check: err=%v, available=%v; want an error and the earlier answer kept", err, c.Available())
	}
}
