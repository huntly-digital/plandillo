// Command fakegithub answers the GitHub REST calls GoReleaser makes during a release, on localhost only,
// so scripts/release-rehearsal.sh can run a real `goreleaser release` without touching GitHub.
// Files committed through the contents API (the Homebrew cask) are written under -out.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

func main() {
	addrFile := flag.String("addr-file", "", "write the base URL here once listening")
	out := flag.String("out", "", "directory for files committed through the contents API")
	flag.Parse()
	if *addrFile == "" || *out == "" {
		log.Fatal("usage: fakegithub -addr-file FILE -out DIR")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	// Rename so the script never reads a half-written file.
	tmp := *addrFile + ".tmp"
	if err := os.WriteFile(tmp, []byte("http://"+ln.Addr().String()+"\n"), 0o600); err != nil {
		log.Fatal(err)
	}
	if err := os.Rename(tmp, *addrFile); err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.Serve(ln, newHandler(*out, log.New(os.Stderr, "", 0))))
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func newHandler(out string, logger *log.Logger) http.Handler {
	var nextID atomic.Int64
	mux := http.NewServeMux()
	api := "/api/v3/repos/{owner}/{repo}"

	mux.HandleFunc("GET /api/v3/rate_limit", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"resources": map[string]any{
			"core": map[string]any{"limit": 5000, "remaining": 5000, "reset": time.Now().Add(time.Hour).Unix()},
		}})
	})
	mux.HandleFunc("GET "+api, func(w http.ResponseWriter, r *http.Request) {
		owner, repo := r.PathValue("owner"), r.PathValue("repo")
		reply(w, http.StatusOK, map[string]any{
			"id": 1, "name": repo, "full_name": owner + "/" + repo, "owner": map[string]any{"login": owner},
			"default_branch": "main",
		})
	})
	// No release exists yet, so GoReleaser creates one.
	mux.HandleFunc("GET "+api+"/releases/tags/{tag}", notFound)
	release := func(w http.ResponseWriter, r *http.Request, status int, id int64) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			reply(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		base := "http://" + r.Host
		path := "/repos/" + r.PathValue("owner") + "/" + r.PathValue("repo") + "/releases/" + strconv.FormatInt(id, 10)
		body["id"] = id
		body["html_url"] = base + path
		body["upload_url"] = base + "/api/uploads" + path + "/assets{?name,label}"
		reply(w, status, body)
	}
	mux.HandleFunc("POST "+api+"/releases", func(w http.ResponseWriter, r *http.Request) {
		release(w, r, http.StatusCreated, nextID.Add(1))
	})
	mux.HandleFunc("PATCH "+api+"/releases/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			notFound(w, r)
			return
		}
		release(w, r, http.StatusOK, id)
	})
	mux.HandleFunc("POST /api/uploads/repos/{owner}/{repo}/releases/{id}/assets", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		reply(w, http.StatusCreated, map[string]any{"id": nextID.Add(1), "name": r.URL.Query().Get("name"), "size": n})
	})
	// The file does not exist yet, so GoReleaser creates it with a PUT.
	mux.HandleFunc("GET "+api+"/contents/{path...}", notFound)
	mux.HandleFunc("PUT "+api+"/contents/{path...}", func(w http.ResponseWriter, r *http.Request) {
		rel := filepath.Join(r.PathValue("owner"), r.PathValue("repo"), filepath.FromSlash(r.PathValue("path")))
		if !filepath.IsLocal(rel) {
			reply(w, http.StatusBadRequest, map[string]any{"message": "path escapes the output directory"})
			return
		}
		var body struct {
			Content []byte `json:"content"` // base64 in JSON, decoded by encoding/json
			Message string `json:"message"`
			Branch  string `json:"branch"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			reply(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		dst := filepath.Join(out, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			reply(w, http.StatusInternalServerError, map[string]any{"message": err.Error()})
			return
		}
		if err := os.WriteFile(dst, body.Content, 0o644); err != nil {
			reply(w, http.StatusInternalServerError, map[string]any{"message": err.Error()})
			return
		}
		logger.Printf("committed %s to branch %q: %s", rel, body.Branch, body.Message)
		reply(w, http.StatusCreated, map[string]any{
			"content": map[string]any{"path": r.PathValue("path"), "sha": "0000000000000000000000000000000000000001"},
			"commit":  map[string]any{"sha": "0000000000000000000000000000000000000002"},
		})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		// GoReleaser always sends its token; a missing one means the config produced an empty token.
		if r.Header.Get("Authorization") == "" {
			reply(rec, http.StatusUnauthorized, map[string]any{"message": "Requires authentication"})
		} else {
			mux.ServeHTTP(rec, r)
		}
		logger.Printf("%s %s -> %d", r.Method, r.URL.Path, rec.status)
	})
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		fmt.Fprintln(os.Stderr, "fakegithub:", err)
	}
}
