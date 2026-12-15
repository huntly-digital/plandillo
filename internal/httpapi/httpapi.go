// Package httpapi serves the REST API, the SSE stream, and wires /mcp and the SPA behind
// the host/origin guard. Every REST call acts as denis.
package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"plandillo/internal/cli/installer"
	"plandillo/internal/events"
	"plandillo/internal/service"
	"plandillo/internal/store"
	"plandillo/skills"
)

type Deps struct {
	OnDemandCheck bool
	Svc           *service.Service
	Bus           *events.Bus
	AllowedHosts  []string
	MCP           http.Handler
	Web           http.Handler
	// SelfAddr is host:port the process listens on; the MCP self-check calls /healthz there. Empty disables
	// the background check.
	SelfAddr string
	// Ctx stops the background self-check; nil means it runs for the life of the process.
	Ctx context.Context
	// SelfHost swaps the MCP self-check hints meant for the server operator for ones meant for a profile user.
	SelfHost bool
}

func Router(d Deps) http.Handler {
	a := &api{svc: d.Svc, bus: d.Bus, mcp: d.MCP, selfAddr: d.SelfAddr, hosts: d.AllowedHosts, selfHost: d.SelfHost, onDemandCheck: d.OnDemandCheck}
	if d.SelfAddr != "" && !d.OnDemandCheck {
		ctx := d.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		go a.checkLoop(ctx)
	}
	r := chi.NewRouter()
	r.Use(middleware.Recoverer, HostGuard(d.AllowedHosts))
	if !d.SelfHost {
		r.Use(localBrowserGuard)
	}
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	// /mcp is both the MCP endpoint and a screen of the web app: a browser navigation gets the app.
	// /mcp/code is the same server in Code Mode (mcpserver/codemode.go), behind the same token.
	mcp := bearer(d.Svc, d.MCP)
	mcpOrApp := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && strings.Contains(req.Header.Get("Accept"), "text/html") {
			d.Web.ServeHTTP(w, req)
			return
		}
		mcp.ServeHTTP(w, req)
	})
	r.Handle("/mcp", mcpOrApp)
	r.Handle("/mcp/code", mcpOrApp)
	r.Route("/api", func(r chi.Router) {
		r.Get("/auth/me", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"mode": "local", "version": service.Version}) })
		r.Get("/projects", a.h(a.listProjects))
		r.Post("/projects", a.h(a.createProject))
		r.Get("/projects/{id}/icon", a.h(a.projectIcon))
		r.Patch("/projects/{id}", a.h(a.updateProject))
		r.Delete("/projects/{id}", a.h(a.deleteProject))
		r.Post("/projects/{id}/restore", a.h(a.restoreProject))
		r.Post("/projects/{id}/archive", a.h(a.archiveProject))
		r.Get("/projects/{id}/export", a.exportProject)
		r.Get("/projects/{id}/statuses", a.h(a.listStatuses))
		r.Post("/projects/{id}/statuses", a.h(a.createStatus))
		r.Post("/projects/{id}/statuses/reorder", a.h(a.reorderStatuses))
		r.Patch("/statuses/{id}", a.h(a.updateStatus))
		r.Delete("/statuses/{id}", a.h(a.deleteStatus))
		r.Get("/projects/{id}/labels", a.h(a.listLabels))
		r.Post("/projects/{id}/labels", a.h(a.createLabel))
		r.Patch("/labels/{id}", a.h(a.updateLabel))
		r.Delete("/labels/{id}", a.h(a.deleteLabel))
		r.Get("/projects/{id}/fields", a.h(a.listFields))
		r.Post("/projects/{id}/fields", a.h(a.createField))
		r.Patch("/fields/{id}", a.h(a.updateField))
		r.Delete("/fields/{id}", a.h(a.deleteField))
		r.Get("/views", a.h(a.listViews))
		r.Post("/views", a.h(a.createView))
		r.Patch("/views/{id}", a.h(a.updateView))
		r.Delete("/views/{id}", a.h(a.deleteView))
		r.Post("/html-documents", a.h(a.publishHTML))
		r.Get("/html-documents/{id}", a.h(a.readHTML))
		r.Delete("/html-documents/{id}", a.h(a.deleteHTML))
		r.Get("/attention", a.h(func(r *http.Request) (any, error) { return a.svc.Attention(r.Context()) }))
		r.Post("/tasks/{id}/triage", a.h(func(r *http.Request) (any, error) {
			var in service.TriageInput
			if err := decode(r, &in); err != nil {
				return nil, err
			}
			return none{}, a.svc.TriageIssue(r.Context(), chi.URLParam(r, "id"), in)
		}))
		r.Get("/today", a.h(a.today))
		r.Get("/search", a.h(a.search))
		r.Get("/tasks", a.h(a.listTasks))
		r.Post("/tasks", a.h(a.createTask))
		r.Post("/tasks/carry-over", a.h(a.carryOver))
		r.Get("/tasks/{id}", a.h(a.getTask))
		r.Patch("/tasks/{id}", a.h(a.updateTask))
		r.Post("/tasks/{id}/move", a.h(a.moveTask))
		r.Delete("/tasks/{id}", a.h(a.deleteTask))
		r.Post("/tasks/{id}/restore", a.h(a.restoreTask))
		r.Post("/tasks/{id}/notes", a.h(a.addNote))
		r.Get("/tasks/{id}/images", a.h(a.taskImages))
		r.Post("/tasks/{id}/images", a.h(a.addTaskImage))
		r.Get("/task-images/{id}", a.h(a.taskImage))
		r.Get("/tasks/{id}/launch", a.h(a.taskLaunch))
		r.Post("/tasks/{id}/launch", a.h(a.queueLaunch))
		r.Delete("/tasks/{id}/launch", a.h(a.cancelLaunch))
		r.Get("/runner-token", a.h(func(r *http.Request) (any, error) { return a.svc.RunnerStatus(r.Context()) }))
		r.Post("/runner-token", a.h(a.createRunnerToken))
		r.Delete("/runner-token", a.h(func(r *http.Request) (any, error) { return none{}, a.svc.RevokeRunnerToken(r.Context()) }))
		// The runner token is checked by the service and works only here; selfhost routes /api/runner/* by it.
		r.Post("/runner/claim", a.h(a.runnerClaim))
		r.Post("/runner/launches/{id}", a.h(a.runnerReport))
		r.Get("/tasks/{id}/pages", a.h(a.taskPages))
		r.Get("/projects/{id}/pages", a.h(a.listPages))
		r.Post("/projects/{id}/pages", a.h(a.createPage))
		r.Get("/pages/{id}", a.h(a.getPage))
		r.Put("/pages/{id}", a.h(a.updatePage))
		r.Put("/pages/{id}/layout", a.h(a.setPageLayout))
		r.Delete("/pages/{id}", a.h(a.deletePage))
		r.Get("/trash", a.h(a.trash))
		r.Get("/trash/projects", a.h(a.trashProjects))
		r.Delete("/trash", a.h(a.purge))
		r.Get("/mcp/status", a.h(a.mcpStatus))
		r.Post("/mcp/check", a.h(a.mcpCheck))
		r.Get("/mcp/settings", a.h(a.mcpSettings))
		r.Patch("/mcp/settings", a.h(a.mcpUpdateSettings))
		skill := func(w http.ResponseWriter, r *http.Request) {
			name := chi.URLParam(r, "name")
			if name == "" {
				name = "plandillo"
			}
			text, ok := skills.Get(name)
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = io.WriteString(w, text)
		}
		r.Get("/mcp/skill", skill)
		r.Get("/mcp/skill/{name}", skill)
		r.Get("/mcp/install.sh", InstallScript)
		r.Get("/mcp/install.ps1", InstallScript)
		r.Get("/cli/install.sh", CLIInstallScript)
		r.Get("/cli/install.ps1", CLIInstallScript)
		r.Get("/mcp/token", a.h(a.mcpToken))
		r.Post("/mcp/token", a.h(a.mcpToken)) // the UI's call; selfhost answers it itself after a password check
		r.Post("/mcp/token/rotate", a.h(a.mcpRotate))
		r.Get("/mcp/calls", a.h(a.mcpCalls))
		r.Delete("/mcp/calls", a.h(a.mcpClearCalls))
		r.Get("/profile", a.h(a.getProfile))
		r.Put("/profile", a.h(a.setProfile))
		r.Get("/push", a.h(a.getPush))
		r.Put("/push", a.h(a.putPush))
		r.Delete("/push", a.h(a.deletePush))
		r.Get("/events", a.events)
		r.Get("/export", a.export)
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) { writeError(w, 404, "not_found", "no such endpoint") })
		r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, 405, "method_not_allowed", "method not allowed")
		})
	})
	r.Handle("/*", d.Web)
	return r
}

// InstallScript serves the one-line installers of the agent skills (install.sh, install.ps1). They hold no secrets (the
// client signs in through the browser), so selfhost serves them without a login too.
func InstallScript(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, ".ps1") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, skills.InstallPs1())
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	_, _ = io.WriteString(w, skills.InstallScript())
}

// CLIInstallScript serves the plandillo-cli installers (install.sh, install.ps1). Like InstallScript they hold no
// secrets, so selfhost serves them without a login too.
func CLIInstallScript(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, ".ps1") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, installer.Ps1)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	_, _ = io.WriteString(w, installer.Sh)
}

// localBrowserGuard keeps the unauthenticated local UI on its own browser origin.
func localBrowserGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			scheme := "http"
			if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
				scheme = "https"
			}
			origin := r.Header.Get("Origin")
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" || origin != "" && !strings.EqualFold(origin, scheme+"://"+r.Host) {
				writeError(w, 403, "forbidden_origin", "origin not allowed")
				return
			}
			if r.ContentLength != 0 && (origin != "" || r.Header.Get("Sec-Fetch-Site") != "") {
				mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || mediaType != "application/json" {
					writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "send application/json")
					return
				}
			}

		}
		next.ServeHTTP(w, r)
	})
}

// HostGuard blocks DNS rebinding (Host allowlist) and browser CSRF (Origin allowlist on API writes).
func HostGuard(allowedHosts []string) func(http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, h := range allowedHosts {
		allowed[strings.ToLower(strings.TrimSpace(h))] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowed[hostname(r.Host)] {
				writeError(w, 403, "forbidden_host", "host not allowed")
				return
			}
			safe := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
			if !safe && strings.HasPrefix(r.URL.Path, "/api/") {
				if o := r.Header.Get("Origin"); o != "" {
					u, err := url.Parse(o)
					if err != nil || !allowed[strings.ToLower(u.Hostname())] {
						writeError(w, 403, "forbidden_origin", "origin not allowed")
						return
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func hostname(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

type verifiedMCPWorkspace struct{}

// WithVerifiedMCPWorkspace binds a verified OAuth request to the exact in-process workspace service.
func WithVerifiedMCPWorkspace(ctx context.Context, svc *service.Service) context.Context {
	return context.WithValue(ctx, verifiedMCPWorkspace{}, svc)
}

// bearer checks the MCP token on every request, so a rotated token takes effect at once.
func bearer(svc *service.Service, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(verifiedMCPWorkspace{}) == svc {
			next.ServeHTTP(w, r)
			return
		}
		token, err := svc.MCPToken(r.Context())
		want := []byte("Bearer " + token)
		if err != nil || token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, 401, "unauthorized", "missing or invalid bearer token")
			return
		}
		next.ServeHTTP(w, r.WithContext(service.AdmitMCPToken(r.Context(), token)))
	})
}

// ---- helpers ----

type api struct {
	onDemandCheck bool
	svc           *service.Service
	bus           *events.Bus
	mcp           http.Handler
	selfAddr      string
	hosts         []string
	selfHost      bool
	last          lastCheck
}

type created struct{ v any } // makes h() answer 201

type none struct{} // makes h() answer 204

func (a *api) h(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		if err != nil {
			var se *service.Error
			switch {
			case errors.As(err, &se):
				writeError(w, statusFor(se.Code), se.Code, se.Message)
			default:
				slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "err", err)
				writeError(w, 500, "internal", "internal error")
			}
			return
		}
		switch c := v.(type) {
		case created:
			writeJSON(w, 201, c.v)
		case projectPNG:
			// icon_url carries ?v=<content hash>: that URL never changes meaning, so the browser may keep it.
			if r.URL.Query().Has("v") {
				w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "private, no-store")
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(c)
		case imageBytes:
			writeImage(w, r, c)
		case none:
			w.WriteHeader(204)
		default:
			writeJSON(w, 200, v)
		}
	}
}

func statusFor(code string) int {
	switch code {
	case "not_found":
		return 404
	case "page_too_large":
		return http.StatusRequestEntityTooLarge
	case "quota_exceeded":
		return http.StatusInsufficientStorage
	case "status_in_use", "conflict", "trash_changed":
		return 409
	case "forbidden":
		return 403
	case "unauthorized":
		return 401
	}
	return 400
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, errCode, msg string) {
	writeJSON(w, code, map[string]any{"error": map[string]string{"code": errCode, "message": msg}})
}

func badRequest(msg string) error { return &service.Error{Code: "validation", Message: msg} }

func decode(r *http.Request, v any) error {
	return decodeLimited(r, v, 1<<20)
}

func decodeLimited(r *http.Request, v any, limit int64) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit)).Decode(v); err != nil {
		return badRequest("invalid JSON body: " + err.Error())
	}
	return nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		return 0, badRequest("id must be a number")
	}
	return id, nil
}

// pathProject returns a project ref for the service: a numeric {id} means that project only,
// so a project whose slug is digits cannot capture it; a slug or key passes through unchanged.
func (a *api) pathProject(r *http.Request) (string, error) {
	ref := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return ref, nil
	}
	p, err := a.svc.GetProject(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return "", &service.Error{Code: "not_found", Message: fmt.Sprintf("project %d not found", id)}
	}
	return p.Slug, err
}

func truthy(s string) bool { return s == "1" || s == "true" }

// ---- projects ----

func (a *api) listProjects(r *http.Request) (any, error) {
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	return a.svc.ProjectPage(r.Context(), truthy(r.URL.Query().Get("include_archived")), false, false, p)
}

type projectPNG []byte

func (a *api) projectIcon(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	data, err := a.svc.ProjectIcon(r.Context(), id)
	return projectPNG(data), err
}

// Push notifications for this device. The subscription address comes in a header, not the URL: it works like a
// password for the device and must stay out of access logs.
func (a *api) getPush(r *http.Request) (any, error) {
	return a.svc.PushState(r.Context(), r.Header.Get("X-Push-Endpoint"))
}

func (a *api) putPush(r *http.Request) (any, error) {
	var in service.PushSubscription
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Origin = "https://" + r.Host // the VAPID contact the push services see: this installation
	return none{}, a.svc.SavePush(r.Context(), in)
}

func (a *api) deletePush(r *http.Request) (any, error) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return none{}, a.svc.RemovePush(r.Context(), in.Endpoint)
}

func (a *api) createProject(r *http.Request) (any, error) {
	var in service.ProjectInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := a.svc.CreateProject(r.Context(), service.ActorDenis, in)
	return created{p}, err
}

func (a *api) updateProject(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.ProjectPatch
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.UpdateProject(r.Context(), service.ActorDenis, id, in)
}

func (a *api) deleteProject(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.svc.DeleteProject(r.Context(), service.ActorDenis, id)
}

func (a *api) restoreProject(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.svc.RestoreProject(r.Context(), service.ActorDenis, id)
}

func (a *api) trashProjects(r *http.Request) (any, error) {
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	return a.svc.ProjectPage(r.Context(), true, true, false, p)
}

// archiveProject archives by default; {"archived": false} brings the project back.
func (a *api) archiveProject(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	archived := true
	var in struct {
		Archived *bool `json:"archived"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Archived != nil {
			archived = *in.Archived
		}
	}
	return a.svc.UpdateProject(r.Context(), service.ActorDenis, id, service.ProjectPatch{Archived: &archived})
}

// ---- statuses, labels, fields, views ----

func (a *api) listStatuses(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.svc.ListStatuses(r.Context(), id)
}

func (a *api) createStatus(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.StatusInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	st, err := a.svc.CreateStatus(r.Context(), service.ActorDenis, id, in)
	return created{st}, err
}

func (a *api) reorderStatuses(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.ReorderStatuses(r.Context(), service.ActorDenis, id, in.IDs)
}

func (a *api) updateStatus(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.StatusPatch
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.UpdateStatus(r.Context(), service.ActorDenis, id, in)
}

// deleteStatus takes ?move_to=<status id> when the status still holds tasks.
func (a *api) deleteStatus(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var moveTo int64
	if v := r.URL.Query().Get("move_to"); v != "" {
		if moveTo, err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, badRequest("move_to must be a status id")
		}
	}
	return none{}, a.svc.DeleteStatus(r.Context(), service.ActorDenis, id, moveTo)
}

func (a *api) listLabels(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.svc.ListLabels(r.Context(), id)
}

func (a *api) createLabel(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in struct{ Name, Color string }
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	l, err := a.svc.CreateLabel(r.Context(), service.ActorDenis, id, in.Name, in.Color)
	return created{l}, err
}

func (a *api) updateLabel(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.LabelPatch
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.UpdateLabel(r.Context(), service.ActorDenis, id, in)
}

func (a *api) deleteLabel(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return none{}, a.svc.DeleteLabel(r.Context(), service.ActorDenis, id)
}

func (a *api) listFields(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.svc.ListFields(r.Context(), id)
}

func (a *api) createField(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.FieldInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	f, err := a.svc.CreateField(r.Context(), service.ActorDenis, id, in)
	return created{f}, err
}

func (a *api) updateField(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.FieldPatch
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.UpdateField(r.Context(), service.ActorDenis, id, in)
}

func (a *api) deleteField(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return none{}, a.svc.DeleteField(r.Context(), service.ActorDenis, id)
}

// listViews returns the global views plus those of ?project= (id, slug or key).
func (a *api) listViews(r *http.Request) (any, error) {
	var pid int64
	if ref := r.URL.Query().Get("project"); ref != "" {
		p, err := a.svc.ResolveProject(r.Context(), ref)
		if err != nil {
			return nil, err
		}
		pid = p.ID
	}
	return a.svc.ListViews(r.Context(), pid)
}

func (a *api) createView(r *http.Request) (any, error) {
	var in service.ViewInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	v, err := a.svc.CreateView(r.Context(), service.ActorDenis, in)
	return created{v}, err
}

func (a *api) updateView(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.ViewPatch
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.UpdateView(r.Context(), service.ActorDenis, id, in)
}

func (a *api) deleteView(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return none{}, a.svc.DeleteView(r.Context(), service.ActorDenis, id)
}

// ---- tasks ----

func intQuery(r *http.Request, key string) (int, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, badRequest(key + " must be a non-negative integer")
	}
	return n, nil
}

func readPage(r *http.Request) (service.ReadPage, error) {
	var p service.ReadPage
	var err error
	if p.Limit, err = intQuery(r, "limit"); err != nil {
		return p, err
	}
	p.Offset, err = intQuery(r, "offset")
	return p, err
}

func (a *api) today(r *http.Request) (any, error) {
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	return a.svc.TodayPage(r.Context(), r.URL.Query().Get("date"), p, false)
}

func (a *api) search(r *http.Request) (any, error) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	return a.svc.Search(r.Context(), q.Get("q"), q.Get("scope"), limit)
}

func (a *api) listTasks(r *http.Request) (any, error) {
	q := r.URL.Query()
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	f := store.TaskFilter{Limit: p.Limit, Offset: p.Offset, Summary: truthy(q.Get("summary")), Status: q.Get("status"), PlannedFor: q.Get("planned_for"), Area: q.Get("area"),
		CreatedBy: q.Get("created_by"), Q: q.Get("q"), IncludeDone: truthy(q.Get("include_done"))}
	if ref := q.Get("project"); ref != "" {
		p, err := a.svc.ResolveProject(r.Context(), ref)
		if err != nil {
			return nil, err
		}
		f.ProjectID = p.ID
	}
	if v := q.Get("parent"); v != "" {
		t, err := a.svc.ResolveTask(r.Context(), v)
		if err != nil {
			return nil, err
		}
		f.ParentID = t.ID
	}
	return a.svc.ListTasks(r.Context(), f)
}

func (a *api) createTask(r *http.Request) (any, error) {
	var in service.NewTask
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Ref, in.ParentRef = "", ""
	ts, err := a.svc.CreateTasks(r.Context(), service.ActorDenis, []service.NewTask{in})
	if err != nil {
		return nil, err
	}
	return created{ts[0]}, nil
}

// taskRef is the {id} of the path: a code like TRK-07 or a numeric id.
func taskRef(r *http.Request) string { return chi.URLParam(r, "id") }

func (a *api) getTask(r *http.Request) (any, error) {
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	return a.svc.TaskPage(r.Context(), taskRef(r), 50, p)
}

func (a *api) updateTask(r *http.Request) (any, error) {
	var in service.Changes
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.UpdateTask(r.Context(), service.ActorDenis, taskRef(r), in)
}

func (a *api) moveTask(r *http.Request) (any, error) {
	var in service.MoveInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.MoveTask(r.Context(), service.ActorDenis, taskRef(r), in)
}

func (a *api) deleteTask(r *http.Request) (any, error) {
	n, err := a.svc.DeleteTasks(r.Context(), service.ActorDenis, []string{taskRef(r)})
	return map[string]int{"trashed": n}, err
}

func (a *api) restoreTask(r *http.Request) (any, error) {
	return a.svc.RestoreTask(r.Context(), service.ActorDenis, taskRef(r))
}

func (a *api) addNote(r *http.Request) (any, error) {
	var in struct {
		BodyMD string `json:"body_md"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	n, err := a.svc.AddNote(r.Context(), service.ActorDenis, taskRef(r), in.BodyMD)
	return created{n}, err
}

// ---- wiki pages ----

func (a *api) listPages(r *http.Request) (any, error) {
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	ref, err := a.pathProject(r)
	if err != nil {
		return nil, err
	}
	return a.svc.WikiPageHeaders(r.Context(), ref, p)
}

func (a *api) createPage(r *http.Request) (any, error) {
	var in struct {
		Title    string  `json:"title"`
		BodyMD   *string `json:"body_md"`
		BodyHTML *string `json:"body_html"`
		ParentID *int64  `json:"parent_id"`
	}
	if err := decodeLimited(r, &in, htmlJSONLimit); err != nil {
		return nil, err
	}
	var md string
	if in.BodyMD != nil {
		if in.BodyHTML != nil {
			return nil, badRequest("provide one of body_md or body_html")
		}
		md = *in.BodyMD
	}
	ref, err := a.pathProject(r)
	if err != nil {
		return nil, err
	}
	pg, err := a.svc.CreatePage(r.Context(), service.ActorDenis, ref,
		service.PageInput{Title: in.Title, BodyMD: md, BodyHTML: in.BodyHTML, ParentID: in.ParentID})
	return created{pg}, err
}

func (a *api) getPage(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	offset, err := intQuery(r, "document_offset")
	if err != nil {
		return nil, err
	}
	return a.svc.PageDocuments(r.Context(), id, offset)
}

func (a *api) updatePage(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Title             *string `json:"title"`
		BodyMD            *string `json:"body_md"`
		BodyHTML          *string `json:"body_html"`
		ParentID          *int64  `json:"parent_id"` // absent or null = unchanged, 0 = top level
		ExpectedUpdatedAt string  `json:"expected_updated_at"`
	}
	if err := decodeLimited(r, &in, htmlJSONLimit); err != nil {
		return nil, err
	}
	return a.svc.UpdatePage(r.Context(), service.ActorDenis, id,
		service.PagePatch{Title: in.Title, BodyMD: in.BodyMD, BodyHTML: in.BodyHTML, ParentID: in.ParentID, ExpectedUpdatedAt: in.ExpectedUpdatedAt})
}

func (a *api) deletePage(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return none{}, a.svc.DeletePage(r.Context(), service.ActorDenis, id)
}

func (a *api) setPageLayout(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.PageLayout
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return none{}, a.svc.SetPageLayout(r.Context(), service.ActorDenis, id, in)
}

func (a *api) taskPages(r *http.Request) (any, error) {
	return a.svc.TaskPages(r.Context(), taskRef(r))
}

func (a *api) carryOver(r *http.Request) (any, error) {
	var in struct{ From, To string }
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	n, err := a.svc.CarryOver(r.Context(), service.ActorDenis, in.From, in.To)
	return map[string]int{"moved": n}, err
}

func (a *api) trash(r *http.Request) (any, error) {
	p, err := readPage(r)
	if err != nil {
		return nil, err
	}
	return a.svc.ListTasks(r.Context(), store.TaskFilter{Limit: p.Limit, Offset: p.Offset, Deleted: true, IncludeDone: true, Summary: true})
}

func (a *api) purge(r *http.Request) (any, error) {
	var seen service.TrashSnapshot
	if err := decode(r, &seen); err != nil {
		return nil, err
	}
	n, err := a.svc.PurgeTrash(r.Context(), seen)
	return map[string]int64{"purged": n}, err
}

type exportWriter struct {
	w          http.ResponseWriter
	controller *http.ResponseController
	deadline   time.Time
}

func (out exportWriter) Write(b []byte) (int, error) {
	deadline := time.Now().Add(30 * time.Second)
	if out.deadline.Before(deadline) {
		deadline = out.deadline
	}
	if err := out.controller.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return 0, err
	}
	return out.w.Write(b)
}

func (a *api) sendExport(w http.ResponseWriter, r *http.Request, projectID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	started := false
	q := r.URL.Query()
	f := store.ExportFilter{Date: q.Get("date"), From: q.Get("from"), To: q.Get("to")}
	if v := q.Get("status"); v != "" {
		f.Statuses = strings.Split(v, ",")
	}
	err := a.svc.WriteExport(ctx, projectID, f, exportWriter{w, controller, deadline}, func(stamp string) {
		started = true
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="plandillo-export-`+stamp[:10]+`.json"`)
	})
	if err != nil {
		if started {
			slog.ErrorContext(r.Context(), "export interrupted", "err", err)
			panic(http.ErrAbortHandler)
		}
		var se *service.Error
		if errors.As(err, &se) {
			writeError(w, statusFor(se.Code), se.Code, se.Message)
			return
		}
		slog.ErrorContext(r.Context(), "export failed", "err", err)
		writeError(w, 500, "internal", "internal error")
		return
	}
}

func (a *api) export(w http.ResponseWriter, r *http.Request) { a.sendExport(w, r, 0) }

func (a *api) exportProject(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, 400, "validation", err.Error())
		return
	}
	a.sendExport(w, r, id)
}

func (a *api) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "internal", "streaming unsupported")
		return
	}
	ch, cancel, ok := a.bus.Subscribe()
	if !ok {
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusTooManyRequests, "too_many_streams", "too many open live-update streams; close a tab or window and try again")
		return
	}
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would otherwise hold events back until its buffer fills
	_, _ = fmt.Fprint(w, ": connected\n\n")
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			b, _ := json.Marshal(e)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		case <-ping.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
		}
		fl.Flush()
	}
}
