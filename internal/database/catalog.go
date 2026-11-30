package database

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"plandillo/internal/slug"
)

// ErrPreviousLayout is returned before changing application tables.
var ErrPreviousLayout = errors.New("this installation uses a previous database layout; select a new empty database for Plandillo")

const catalogDDL = `
CREATE TABLE plandillo_installation(version INTEGER PRIMARY KEY CHECK(version=2), last_backup_at TEXT);
INSERT INTO plandillo_installation(version) VALUES(2);
CREATE TABLE users(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 username TEXT NOT NULL UNIQUE,
 name TEXT NOT NULL,
 photo BLOB,
 is_active INTEGER NOT NULL DEFAULT 1 CHECK(is_active IN (0,1)),
 role TEXT NOT NULL CHECK(role IN ('admin','user')),
 is_admin INTEGER GENERATED ALWAYS AS (CASE WHEN role='admin' THEN 1 ELSE 0 END) STORED,
 created_at INTEGER NOT NULL,
 updated_at INTEGER NOT NULL
);
CREATE TABLE password_credentials(user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,password_hash TEXT NOT NULL);
CREATE TABLE workspaces(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 owner_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 name TEXT NOT NULL,
 slug TEXT NOT NULL DEFAULT '',
 icon TEXT NOT NULL DEFAULT 'board',
 icon_png BLOB,
 generation TEXT NOT NULL UNIQUE,
 mcp_token TEXT,
 token_digest TEXT UNIQUE,
 mcp_access_mode TEXT NOT NULL DEFAULT 'rw' CHECK(mcp_access_mode IN ('rw','ro')),
 mcp_disabled_tools TEXT NOT NULL DEFAULT '["delete_tasks"]',
 archived_at INTEGER,
 created_at INTEGER NOT NULL,
 updated_at INTEGER NOT NULL
);
CREATE INDEX workspaces_owner ON workspaces(owner_user_id,archived_at,id);
CREATE UNIQUE INDEX workspaces_slug ON workspaces(owner_user_id,slug);
` + pushDDL + agentsDDL

// Web Push (PLANDILLO_PUSH): the installation's VAPID key and one row per subscribed device. The device belongs
// to the account that subscribed it last; workspace_id is where its morning reminder looks.
const pushDDL = `
CREATE TABLE push_vapid(id INTEGER PRIMARY KEY CHECK(id=1), private_key TEXT NOT NULL);
CREATE TABLE push_subscriptions(
 endpoint TEXT PRIMARY KEY,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
 p256dh TEXT NOT NULL,
 auth TEXT NOT NULL,
 agent_done INTEGER NOT NULL DEFAULT 1 CHECK(agent_done IN (0,1)),
 morning TEXT NOT NULL DEFAULT '',
 tz TEXT NOT NULL,
 lang TEXT NOT NULL,
 origin TEXT NOT NULL,
 last_morning TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL
);
CREATE INDEX push_subscriptions_user ON push_subscriptions(user_id);
`

// Agent profiles belong to an owner: a CEO (no home workspace) can join any of the owner's workspaces, a developer or
// QA is tied to its home workspace. workspace_agents is the per-workspace team; the composite keys keep a profile and
// its workspaces within one owner.
const agentsDDL = `
CREATE UNIQUE INDEX workspaces_owner_id ON workspaces(owner_user_id,id);
CREATE TABLE agents(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 owner_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 home_workspace_id INTEGER,
 role TEXT NOT NULL CHECK(role IN ('ceo','developer','qa')),
 name TEXT NOT NULL,
 title TEXT NOT NULL DEFAULT '',
 instructions TEXT NOT NULL DEFAULT '',
 instructions_version INTEGER NOT NULL DEFAULT 1,
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
 UNIQUE(owner_user_id,id),
 FOREIGN KEY(owner_user_id,home_workspace_id) REFERENCES workspaces(owner_user_id,id) ON DELETE CASCADE
);
CREATE TABLE workspace_agents(
 workspace_id INTEGER NOT NULL,
 agent_id INTEGER NOT NULL,
 owner_user_id INTEGER NOT NULL,
 active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
 reports_to INTEGER,
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
 PRIMARY KEY(workspace_id,agent_id),
 CHECK(reports_to IS NULL OR reports_to<>agent_id),
 FOREIGN KEY(owner_user_id,workspace_id) REFERENCES workspaces(owner_user_id,id) ON DELETE CASCADE,
 FOREIGN KEY(owner_user_id,agent_id) REFERENCES agents(owner_user_id,id) ON DELETE CASCADE,
 -- No ON DELETE on purpose (SET NULL would also null workspace_id): deleting a profile must first clear reports_to that points to it.
 FOREIGN KEY(workspace_id,reports_to) REFERENCES workspace_agents(workspace_id,agent_id)
);
CREATE INDEX workspace_agents_agent ON workspace_agents(agent_id);
`

// Codes, access tokens and refresh tokens have independent lifetimes. Only their digests
// reach storage. A used refresh token identifies its family until the grant expires.
const oauthSchema = `
CREATE TABLE IF NOT EXISTS oauth_grants (
 id TEXT PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
 credential_epoch TEXT NOT NULL, client_id TEXT NOT NULL, client_name TEXT NOT NULL, resource TEXT NOT NULL,
 redirect_uri TEXT NOT NULL, scope TEXT NOT NULL, challenge TEXT NOT NULL,
 code_hash TEXT UNIQUE, access_hash TEXT UNIQUE, refresh_hash TEXT UNIQUE,
 access_until INTEGER NOT NULL DEFAULT 0, expires INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS oauth_grants_workspace ON oauth_grants(workspace_id);
CREATE INDEX IF NOT EXISTS oauth_grants_expiry ON oauth_grants(expires);
CREATE TABLE IF NOT EXISTS oauth_used_refresh (
 token_hash TEXT PRIMARY KEY, grant_id TEXT NOT NULL REFERENCES oauth_grants(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS oauth_used_family ON oauth_used_refresh(grant_id);
`

func (d *DB) EnsureCatalog(tx *Tx) error {
	var versioned, occupied bool
	q := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='plandillo_installation'),EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%')"
	if d.Postgres {
		q = "SELECT to_regclass('plandillo_installation') IS NOT NULL, EXISTS(SELECT 1 FROM pg_catalog.pg_tables WHERE schemaname=current_schema())"
	}
	if err := tx.QueryRow(q).Scan(&versioned, &occupied); err != nil {
		return err
	}
	if versioned {
		var version int
		if err := tx.QueryRow("SELECT version FROM plandillo_installation").Scan(&version); err != nil {
			return err
		}
		if version != 2 && (d.Postgres || version != 3) {
			return ErrPreviousLayout
		}
		if err := d.ensureOAuthCatalog(tx); err != nil {
			return err
		}
		return applyMigrations(tx, false)
	}
	if !occupied && d.Postgres && strings.HasSuffix(d.schema, "_auth") {
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname ~ '^plandillo_user_[1-9][0-9]*$')").Scan(&occupied); err != nil {
			return err
		}
	}
	if occupied {
		return ErrPreviousLayout
	}
	ddl := d.catalogDDL(catalogDDL)
	if _, err := tx.Exec(ddl); err != nil {
		return err
	}
	if err := d.ensureOAuthCatalog(tx); err != nil {
		return err
	}
	return applyMigrations(tx, true) // the DDL above is already the latest layout
}

// reservedSlugs are first segments of addresses outside a workspace (server routes, sign-in pages, old /w/<id>/
// links) and the app's own pages, which an address without a workspace is redirected into.
var reservedSlugs = map[string]bool{"api": true, "assets": true, "healthz": true, "mcp": true, "oauth": true, "register": true,
	"recover": true, "invite": true, "w": true, "p": true, "t": true, "attention": true, "integrations": true, "trash": true, "settings": true}

// SpaceSlug is a free address word for a new workspace of owner: its name in a-z0-9 words, then -2, -3… on a clash.
func (t *Tx) SpaceSlug(owner int64, name string) (string, error) {
	base := slug.ASCII(name)
	if base == "" || reservedSlugs[base] || strings.Trim(base, "0123456789") == "" { // all digits would read as an ID
		base = strings.TrimSuffix("space-"+base, "-")
	}
	s := base
	for i := 2; ; i++ {
		var taken bool
		if err := t.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE owner_user_id=? AND slug=?)", owner, s).Scan(&taken); err != nil || !taken {
			return s, err
		}
		s = base + "-" + strconv.Itoa(i)
	}
}

// catalogDDL writes catalog DDL (SQLite types) in this database's dialect.
func (d *DB) catalogDDL(ddl string) string {
	if d.Postgres {
		ddl = strings.ReplaceAll(ddl, "INTEGER PRIMARY KEY AUTOINCREMENT", "BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY")
		ddl = strings.ReplaceAll(ddl, "INTEGER", "BIGINT")
		ddl = strings.ReplaceAll(ddl, "BLOB", "BYTEA")
	}
	return ddl
}

func (d *DB) ensureOAuthCatalog(tx *Tx) error {
	ddl := oauthSchema
	if d.Postgres {
		ddl = strings.ReplaceAll(ddl, "INTEGER", "BIGINT")
	}
	_, err := tx.Exec(ddl)
	return err
}

// CheckSQLiteLayout examines an existing file before the writable connection changes
// its journal mode or file permissions. A missing or empty file is a fresh install.
func CheckSQLiteLayout(path string) error {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var valid, occupied bool
	err = db.QueryRowContext(context.Background(), "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='plandillo_installation'),EXISTS(SELECT 1 FROM sqlite_master WHERE name NOT LIKE 'sqlite_%')").Scan(&valid, &occupied)
	if err == nil && occupied && !valid {
		return ErrPreviousLayout
	}
	return err
}
