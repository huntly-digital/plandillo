package desktop

import (
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func jsonAnswer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/me" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestCheckRemoteAcceptsOnlyAPlandilloOrigin(t *testing.T) {
	local := serve(t, jsonAnswer(200, `{"mode":"local","user":{"id":1}}`))
	loggedOut := serve(t, jsonAnswer(401, `{"error":{"code":"unauthorized","message":"not logged in"}}`))
	html := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>hi</html>")) })
	otherJSON := serve(t, jsonAnswer(200, `{"status":"ok"}`))
	elsewhere := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://elsewhere.example/", 302) })
	ctx := t.Context()
	for _, tc := range []struct {
		raw, want, wantErr string
	}{
		{local.URL + "/boards/x?y=1#z", local.URL, ""}, // a page address is cut down to the origin
		{" " + loggedOut.URL + " ", loggedOut.URL, ""}, // a selfhost installation asks to log in
		{html.URL, "", "does not answer like Plandillo (HTTP 200)"},
		{otherJSON.URL, "", "does not answer like Plandillo"},
		{elsewhere.URL, "", "redirects to elsewhere.example"},
		{"", "", "enter the address"},
		{"https://", "", "must look like"},
		{"https://user:pw@plan.example.com", "", "must look like"},
		{"http://plan.example.com", "", "use https"},
		{"ftp://plan.example.com", "", "use https"},
	} {
		got, err := CheckRemote(ctx, tc.raw)
		if tc.wantErr == "" {
			if err != nil || got != tc.want {
				t.Errorf("%q: %q %v, want %q", tc.raw, got, err, tc.want)
			}
			continue
		}
		var bad BadAddress
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%q: %q %v, want error %q", tc.raw, got, err, tc.wantErr)
		} else if !errorsAs(err, &bad) {
			t.Errorf("%q: %T is not a BadAddress", tc.raw, err)
		}
	}
	// Without a scheme the address is read as https (a connection attempt the test does not make).
	if _, err := CheckRemote(ctx, "plan.example.com:1"); err == nil || !strings.Contains(err.Error(), "https://plan.example.com:1 does not answer") {
		t.Fatalf("scheme default: %v", err)
	}
}

func errorsAs(err error, target *BadAddress) bool {
	b, ok := err.(BadAddress)
	*target = b
	return ok
}

func TestIsPlandilloAndListen(t *testing.T) {
	local := serve(t, jsonAnswer(200, `{"mode":"local"}`))
	if !IsPlandillo(t.Context(), local.URL) {
		t.Fatal("a local board was not recognised")
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	if IsPlandillo(t.Context(), "http://"+closed.Addr().String()) {
		t.Fatal("a closed port was taken for Plandillo")
	}

	// Listen skips a port another program holds on 127.0.0.1 and takes the next preferred one.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	free := freePort(t)
	ln, err := Listen(Port(taken), free)
	if err != nil || Port(ln) != free {
		t.Fatalf("preferred: %v %v, want %d", ln.Addr(), err, free)
	}
	_ = ln.Close()
	// A port held only on ::1 counts as taken too, where the machine has IPv6 (not on Windows: the shortcut in Listen).
	if six, err := net.Listen("tcp", "[::1]:0"); err == nil && runtime.GOOS != "windows" {
		defer func() { _ = six.Close() }()
		if ln, err = Listen(Port(six)); err != nil || Port(ln) == Port(six) {
			t.Fatalf("port held on ::1 was reused: %v %v", ln.Addr(), err)
		}
		_ = ln.Close()
	}
	// Nothing preferred, or every preferred port taken: any free port.
	if ln, err = Listen(Port(taken), 0, 70000); err != nil || Port(ln) == 0 || Port(ln) == Port(taken) {
		t.Fatalf("fallback: %v %v", ln.Addr(), err)
	}
	_ = ln.Close()
}

// freePort finds a port that is free on both loopback addresses.
func freePort(t *testing.T) int {
	t.Helper()
	for range 20 {
		ln4, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p := Port(ln4)
		ln6, err6 := net.Listen("tcp", "[::1]:"+strconv.Itoa(p))
		_ = ln4.Close()
		if err6 == nil {
			_ = ln6.Close()
		}
		if err6 == nil || !strings.Contains(err6.Error(), "address already in use") {
			return p
		}
	}
	t.Fatal("no port free on both loopback addresses")
	return 0
}
