// Package server wires a Plandillo installation: storage, workspaces, the HTTP handler and housekeeping.
// cmd/plandillo runs it from the environment; the desktop application runs it in-process with a Config built in code.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"plandillo/internal/auth"
	"plandillo/internal/config"
	"plandillo/internal/database"
	"plandillo/internal/desktop"
	"plandillo/internal/events"
	"plandillo/internal/httpapi"
	"plandillo/internal/mcpserver"
	"plandillo/internal/push"
	"plandillo/internal/selfhost"
	"plandillo/internal/service"
	"plandillo/internal/store"
	"plandillo/internal/update"
	"plandillo/internal/web"
)

// Options are the hooks of the desktop application; the plain server passes none.
type Options struct {
	// Desktop is the desktop application hosting the server: /api/auth/me reports it, the /api/desktop routes
	// call it, and a task an agent finished is reported to it instead of Web Push.
	Desktop *desktop.App
}

// Run serves cfg on ln until ctx ends, then shuts down gracefully; ln is closed on return. Both modes share the
// account catalog; selfhost resolves owners from authenticated sessions.
func Run(ctx context.Context, cfg config.Config, ln net.Listener, opts Options) error {
	defer func() { _ = ln.Close() }()
	cfg.Addr = listenAddr(cfg.Addr, ln)
	if opts.Desktop != nil && cfg.Push {
		return errors.New("the desktop application reports finished tasks itself: turn Web Push off")
	}
	if cfg.SelfHost && cfg.MCPToken != "" { // PLANDILLO_SEED is ignored silently: .env.example sets it, and the README says so
		slog.Warn("PLANDILLO_MCP_TOKEN is ignored in selfhost mode: every workspace has its own token")
	}
	var ad *auth.DB
	proxies, err := config.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return err
	}
	if cfg.PostgresDSN != "" {
		ad, err = auth.OpenPostgres(cfg.PostgresDSN)
	} else {
		for _, name := range []string{"auth.db", "users"} {
			legacy := filepath.Join(cfg.DataDir, name)
			if filepath.Clean(legacy) == filepath.Clean(cfg.DB) {
				continue
			}
			_, statErr := os.Stat(legacy)
			if statErr == nil {
				return fmt.Errorf("previous selfhost layout detected in %s; choose an empty data directory", cfg.DataDir)
			}
			if !os.IsNotExist(statErr) {
				return statErr
			}
		}
		if err = database.CheckSQLiteLayout(cfg.DB); err != nil {
			return err
		}
		// Opening the database applies pending migrations; keep the previous layout to roll back to.
		var copied string
		if copied, err = database.BackupBeforeMigrations(cfg.DB, cfg.BackupDir, time.Now()); err != nil {
			return fmt.Errorf("back up before migrating: %w", err)
		}
		if copied != "" {
			slog.Info("database copied before migration", "path", copied)
		}
		ad, err = auth.Open(cfg.DB)
	}
	if err != nil {
		return fmt.Errorf("open auth database: %w", err)
	}
	defer func() {
		if err := ad.Close(); err != nil {
			slog.Error("close auth database", "err", err)
		}
	}()
	mode := "selfhost"
	if !cfg.SelfHost {
		mode = "local"
	}
	if err = ad.PinMode(mode); err != nil {
		return err
	}
	if cfg.SelfHost {
		key, err := totpKey(cfg.DataDir, cfg.PostgresDSN != "")
		if err != nil {
			return err
		}
		if err = ad.ConfigureTOTP(key); err != nil {
			return err
		}
	}
	if cfg.PostgresDSN != "" {
		ad.Connection().SetPool(cfg.PostgresConns)
	}
	shared, err := store.Shared(ad.Connection(), cfg.DB)
	if err != nil {
		return err
	}
	var localID, firstID int64
	if !cfg.SelfHost {
		localID, err = store.EnsureLocalUser(ad.Connection())
		if err != nil {
			return err
		}
		firstID = 1 // immutable first workspace of a clean local installation
	}

	sites, err := selfhost.PasskeySites(cfg.AllowedHosts, cfg.Addr, cfg.PasskeyOrigin)
	if err != nil {
		return err
	}
	runner := mcpserver.NewRunner(cfg.RunnerSocket)
	buildRouter := func(wctx context.Context, svc *service.Service, bus *events.Bus) http.Handler {
		return httpapi.Router(httpapi.Deps{
			Svc: svc, Bus: bus, AllowedHosts: cfg.AllowedHosts, SelfAddr: cfg.Addr, Ctx: wctx, SelfHost: cfg.SelfHost, Desktop: opts.Desktop != nil, OnDemandCheck: true,
			MCP: mcpserver.IsolatedHandler(svc, cfg.Loc, runner), Web: web.Handler(),
		})
	}
	ws := selfhost.NewWorkspaces(ctx, cfg.DataDir, cfg.Loc, buildRouter)
	ws.UsePostgres(cfg.PostgresDSN)
	envToken := ""
	if localID != 0 {
		envToken = cfg.MCPToken
	}
	ws.UseShared(shared, envToken, firstID)
	defer ws.Close()
	if cfg.Push {
		p, err := push.Open(ctx, ad.Connection())
		if err != nil {
			return fmt.Errorf("push notifications: %w", err)
		}
		ws.UsePush(p)
		go p.Run(ctx, ws.TodayOpen)
		slog.Info("push notifications on: sent through the browsers' push services (Google, Apple, Mozilla, Microsoft)")
	} else if opts.Desktop != nil && opts.Desktop.AgentDone != nil {
		ws.UseAgentDone(opts.Desktop.AgentDone)
	}

	{
		userCount, err := ad.UserCount()
		if err != nil {
			return err
		}

		if localID != 0 && cfg.Seed != "" {
			u, err := ad.ByID(localID)
			if err != nil {
				return err
			}
			ws, err := ws.Open(ctx, u)
			if err != nil {
				return err
			}
			if _, statErr := os.Stat(cfg.Seed); statErr == nil {
				if _, err = ws.Svc.Seed(ctx, cfg.Seed); err != nil {
					return err
				}
			}
		}
		go maintenanceShared(ctx, shared, cfg.BackupDir)
		// Earlier versions kept a one-time setup code here; it is no longer used.
		if err := os.Remove(filepath.Join(cfg.DataDir, "setup-code")); err != nil && !os.IsNotExist(err) {
			slog.Error("remove old setup code", "err", err)
		}
		if userCount == 0 && localID == 0 {
			slog.Info("first run: open Plandillo in a browser; the first account you create becomes the administrator")
		}
	}
	if cfg.PostgresDSN != "" {
		slog.Info("PostgreSQL storage enabled; configure external database backups (pg_dump or PITR)")
	}
	var backup func(time.Time) (string, error) // on-demand snapshots for the admin Backups page; SQLite only
	if cfg.PostgresDSN == "" {
		backup = func(now time.Time) (string, error) {
			path, err := shared.Backup(cfg.BackupDir, store.BackupKeep, now)
			if err == nil {
				err = shared.RecordBackup(now)
			}
			return path, err
		}
	}
	var updates *update.Checker
	if cfg.UpdateCheck {
		if updates = update.New(service.Version); updates != nil {
			go updates.Run(ctx)
		}
	}
	handler := selfhost.Handler(selfhost.Options{LocalID: localID,
		TrustedProxies: proxies, Passkeys: sites, Auth: ad, WS: ws, Web: web.Handler(), AllowedHosts: cfg.AllowedHosts, RunnerReady: runner.Ready,
		BackupDir: cfg.BackupDir, Backup: backup, Update: updates.Available, Desktop: opts.Desktop,
	})
	return serve(ctx, cfg, ln, accessLog(handler))
}

// listenAddr is the address the rest of the server should report. A port of 0 (the desktop application takes any
// free port) is replaced by the port ln got, because the passkey origins and the MCP self-check are built from it.
func listenAddr(addr string, ln net.Listener) string {
	if _, port, err := net.SplitHostPort(addr); err == nil && port == "0" {
		return ln.Addr().String()
	}
	return addr
}

// newServer configures the HTTP server. It speaks HTTP/1.1 and HTTP/2: over TLS when PLANDILLO_TLS_CERT is set
// (browsers then multiplex every request and the live-update stream over one connection), and as cleartext h2c
// with prior knowledge for a reverse proxy that forwards that way (Caddy: reverse_proxy h2c://...). Go's server has
// no HTTP/3; a proxy in front provides it (docs/hosting.md).
func newServer(ctx context.Context, addr string, h http.Handler) *http.Server {
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetHTTP2(true)
	p.SetUnencryptedHTTP2(true)
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		Protocols:         &p,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,                                   // drop idle keep-alive connections; open streams (SSE) are not idle
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends SSE streams on shutdown
	}
}

// serve runs h on ln until ctx ends, then shuts down gracefully.
func serve(ctx context.Context, cfg config.Config, ln net.Listener, h http.Handler) error {
	srv := newServer(ctx, cfg.Addr, h)
	errc := make(chan error, 1)
	if cfg.TLSCert != "" {
		go func() { errc <- srv.ServeTLS(ln, cfg.TLSCert, cfg.TLSKey) }()
	} else {
		go func() { errc <- srv.Serve(ln) }()
	}
	mode, storage := "local", "sqlite"
	if cfg.SelfHost {
		mode = "selfhost"
	}
	if cfg.PostgresDSN != "" {
		storage = "postgres"
	}
	slog.Info("Plandillo listening", "version", service.Version, "addr", cfg.Addr, "tls", cfg.TLSCert != "", "mode", mode, "storage", storage, "log_level", cfg.LogLevel.String())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	slog.Info("stopped")
	return nil
}

func maintenanceShared(ctx context.Context, base *store.Store, dir string) {
	for {
		now := time.Now()
		if path, err := base.Backup(dir, store.BackupKeep, now); err != nil {
			slog.Error("database backup failed", "err", err)
		} else if path != "" {
			if err := base.RecordBackup(now); err != nil {
				slog.Error("record database backup", "err", err)
			}
		}
		if err := base.PurgeExpiredCalls(ctx, now); err != nil {
			slog.Error("clean MCP log", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}
