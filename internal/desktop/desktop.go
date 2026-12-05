// Package desktop is the server side of the desktop application that needs no Wails: what /api/auth/me reports
// about the app and the /api/desktop routes its page calls. cmd/plandillo-desktop fills App with the platform calls.
package desktop

import (
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"plandillo/internal/store"
)

// App is what the desktop application offers the server. A nil function means the platform has no such feature,
// and the matching route is not served.
type App struct {
	Version      string
	OpenURL      func(string) error // opens an http or https URL in the system browser
	Autostart    func() bool        // whether the app starts at login
	SetAutostart func(bool) error
	AgentDone    func(store.Task) // an agent moved a task to done: show a notification
}

// Info is the desktop field of /api/auth/me.
type Info struct {
	Version   string `json:"version"`
	Autostart *bool  `json:"autostart,omitempty"` // absent when the platform has no launch at login
}

func (a *App) Info() Info {
	in := Info{Version: a.Version}
	if a.Autostart != nil {
		v := a.Autostart()
		in.Autostart = &v
	}
	return in
}

// Handler serves the routes mounted at /api/desktop. Every route is a POST, so the browser always sends Origin and
// the caller can demand it; the caller also puts the handler behind the session.
func (a *App) Handler() http.Handler {
	r := chi.NewRouter()
	if a.OpenURL != nil {
		r.Post("/open", a.open)
	}
	if a.SetAutostart != nil {
		r.Post("/autostart", a.setAutostart)
	}
	return r
}

// open opens an absolute http(s) URL outside the app: the WebView has no new-window delegate, so the page sends
// external links here instead of target=_blank.
func (a *App) open(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &in) {
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		writeError(w, 400, "validation", "url must be an absolute http or https address without credentials")
		return
	}
	if err := a.OpenURL(u.String()); err != nil {
		writeError(w, 500, "internal", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) setAutostart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := a.SetAutostart(in.Enabled); err != nil {
		writeError(w, 500, "internal", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(v); err != nil {
		writeError(w, 400, "validation", "invalid JSON body")
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}
