package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseFlowCommitsTheCask(t *testing.T) {
	out := t.TempDir()
	srv := httptest.NewServer(newHandler(out, log.New(io.Discard, "", 0)))
	defer srv.Close()

	call := func(method, path, body string, token bool) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token {
			req.Header.Set("Authorization", "Bearer dummy")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var got map[string]any
		_ = json.NewDecoder(res.Body).Decode(&got)
		return res.StatusCode, got
	}

	if code, _ := call("GET", "/api/v3/repos/o/r", "", false); code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d, want 401", code)
	}
	if code, _ := call("GET", "/api/v3/repos/o/r/releases/tags/v9.9.9", "", true); code != http.StatusNotFound {
		t.Fatalf("release by tag: got %d, want 404", code)
	}
	code, rel := call("POST", "/api/v3/repos/o/r/releases", `{"tag_name":"v9.9.9","draft":true}`, true)
	if code != http.StatusCreated || rel["tag_name"] != "v9.9.9" || !strings.HasPrefix(rel["upload_url"].(string), srv.URL+"/api/uploads/repos/o/r/releases/1/assets") {
		t.Fatalf("create release: %d %v", code, rel)
	}
	if code, _ := call("POST", "/api/uploads/repos/o/r/releases/1/assets?name=a.tar.gz", "bytes", true); code != http.StatusCreated {
		t.Fatalf("upload: got %d", code)
	}
	if code, rel := call("PATCH", "/api/v3/repos/o/r/releases/1", `{"draft":false}`, true); code != http.StatusOK || rel["id"] != float64(1) {
		t.Fatalf("publish release: %d %v", code, rel)
	}
	// "Y2Fzaw==" is base64 for "cask".
	if code, _ := call("PUT", "/api/v3/repos/o/tap/contents/Casks/x.rb", `{"content":"Y2Fzaw==","branch":"main"}`, true); code != http.StatusCreated {
		t.Fatalf("put contents: got %d", code)
	}
	got, err := os.ReadFile(filepath.Join(out, "o", "tap", "Casks", "x.rb"))
	if err != nil || string(got) != "cask" {
		t.Fatalf("committed file: %q, %v", got, err)
	}
	if code, _ := call("PUT", "/api/v3/repos/o/tap/contents/..%2F..%2F..%2Fescape", `{"content":""}`, true); code == http.StatusCreated {
		t.Fatal("path traversal: a file outside -out was accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(out), "escape")); err == nil {
		t.Fatal("path traversal: a file was written outside -out")
	}
}
