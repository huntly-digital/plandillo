// Package desktop is the server side of the desktop application that needs no Wails: what /api/auth/me reports
// about the app, the /api/desktop routes its page calls, the settings, port and address checks behind them, and
// the self-updater that swaps the app bundle for a release. cmd/plandillo-desktop fills App with the platform calls.
package desktop

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"plandillo/internal/store"
)

// App is what the desktop application offers the server. A nil function means the platform has no such feature,
// and the matching route is not served. Every function must return at once and never panic: AgentDone runs right
// after the commit that finished the task.
type App struct {
	Version      string
	OpenURL      func(string) error // opens an http or https URL in the system browser
	Autostart    func() bool        // whether the app starts at login
	SetAutostart func(bool) error
	AgentDone    func(slug string, t store.Task) // an agent moved a task to done: notify, linking /<slug>/t/<code>
	// Connect shows the installation at the given address in the window instead of the local board; a BadAddress
	// error says what is wrong with the address.
	Connect func(string) error
	// Notifications and SetNotifications are the system notification settings: on or off, and the local time of the
	// morning summary as HH:MM, empty for none.
	Notifications    func() (enabled bool, morning string)
	SetNotifications func(enabled bool, morning string) error
	// Update replaces the app with the given release (1.2.3) and relaunches it once the page has its answer; a
	// Refused error says why the release cannot be installed. Nil where the app cannot replace itself.
	Update func(version string) error
}

// Info is the desktop field of /api/auth/me.
type Info struct {
	Version       string             `json:"version"`
	Autostart     *bool              `json:"autostart,omitempty"`     // absent when the platform has no launch at login
	Notifications *NotificationsInfo `json:"notifications,omitempty"` // absent when the platform has no notifications
	Update        bool               `json:"update,omitempty"`        // the app can replace itself with a newer release
}

type NotificationsInfo struct {
	Enabled bool   `json:"enabled"`
	Morning string `json:"morning"`
}

func (a *App) Info() Info {
	in := Info{Version: a.Version}
	if a.Autostart != nil {
		v := a.Autostart()
		in.Autostart = &v
	}
	if a.Notifications != nil {
		enabled, morning := a.Notifications()
		in.Notifications = &NotificationsInfo{Enabled: enabled, Morning: morning}
	}
	in.Update = a.Update != nil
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
	if a.Connect != nil {
		r.Post("/connect", a.connect)
	}
	if a.SetNotifications != nil {
		r.Post("/notifications", a.setNotifications)
	}
	if a.Update != nil {
		r.Post("/update", a.update)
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
		writeHookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Refused is a hook's refusal the user can act on (a denied system permission, say). The route answers it with 400
// and the text, like a BadAddress, so the page shows the text instead of a server failure.
type Refused string

func (e Refused) Error() string { return string(e) }

func writeHookError(w http.ResponseWriter, err error) {
	var bad BadAddress
	var refused Refused
	switch {
	case errors.As(err, &bad):
		writeError(w, 400, "validation", bad.Error())
	case errors.As(err, &refused):
		writeError(w, 400, "validation", refused.Error())
	default:
		writeError(w, 500, "internal", err.Error())
	}
}

func (a *App) setAutostart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := a.SetAutostart(in.Enabled); err != nil {
		writeHookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) connect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := a.Connect(in.URL); err != nil {
		writeHookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) setNotifications(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool   `json:"enabled"`
		Morning string `json:"morning"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !ValidMorning(in.Morning) {
		writeError(w, 400, "validation", "morning must be a time of day as HH:MM, or empty for no morning summary")
		return
	}
	if err := a.SetNotifications(in.Enabled, in.Morning); err != nil {
		writeHookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// update installs the release the page names: the version it got from /api/auth/me, the server's own update check.
func (a *App) update(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version string `json:"version"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !releaseVersion.MatchString(in.Version) {
		writeError(w, 400, "validation", "version must be a release number like 1.2.3")
		return
	}
	if err := a.Update(in.Version); err != nil {
		writeHookError(w, err)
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
