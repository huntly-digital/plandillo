package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Schema changes after the baseline (catalogDDL here, shared_sqlite.sql and shared_postgres.sql in store) are numbered
// steps. Every start applies the missing ones inside the transaction that checks the catalog, so a failed step leaves
// the database as it was. A fresh install already has the latest layout and records every step as applied.
// To change the schema: append a step here and make the same change in the baselines.
var migrations = []migration{
	{1, "workspace slugs", addSpaceSlugs},
	{2, "web push", func(tx *Tx) error { _, err := tx.Exec(tx.db.catalogDDL(pushDDL)); return err }},
	{3, "task and page ids are never reused", autoincrementIDs},
	{4, "task images", addTaskImages},
	{5, "project repository link", addProjectRepo},
	{6, "codex launches", addLaunchRequests},
	// 7 is "workspace agents" on the dev branch: databases that ran that build have it recorded.
	{8, "unsaved recovery code", addRecoveryUnsaved},
}

type migration struct {
	id   int
	name string
	up   func(*Tx) error
}

const migrationsDDL = "CREATE TABLE IF NOT EXISTS plandillo_migrations(id BIGINT PRIMARY KEY, name TEXT NOT NULL, applied_at BIGINT NOT NULL)"

func applyMigrations(tx *Tx, fresh bool) error {
	if _, err := tx.Exec(migrationsDDL); err != nil {
		return err
	}
	done, err := appliedMigrations(tx.Query)
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if done[m.id] {
			continue
		}
		if !fresh {
			slog.Info("applying database migration", "id", m.id, "name", m.name)
			if err := m.up(tx); err != nil {
				return fmt.Errorf("migration %d (%s): %w", m.id, m.name, err)
			}
		}
		if _, err := tx.Exec("INSERT INTO plandillo_migrations(id,name,applied_at) VALUES (?,?,?)", m.id, m.name, time.Now().Unix()); err != nil {
			return err
		}
	}
	return nil
}

func appliedMigrations(query func(string, ...any) (*sql.Rows, error)) (map[int]bool, error) {
	rows, err := query("SELECT id FROM plandillo_migrations")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	done := map[int]bool{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		done[id] = true
	}
	return done, rows.Err()
}

// BackupBeforeMigrations copies the SQLite database at path into dir when this start is going to migrate it, so the
// previous layout can be restored. It returns the copy's path, or "" for a new file or one with nothing pending.
func BackupBeforeMigrations(path, dir string, now time.Time) (string, error) {
	if info, err := os.Stat(path); os.IsNotExist(err) || err == nil && info.Size() == 0 {
		return "", nil
	} else if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}).String())
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	var installed, numbered bool
	if err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='plandillo_installation'),EXISTS(SELECT 1 FROM sqlite_master WHERE name='plandillo_migrations')").Scan(&installed, &numbered); err != nil || !installed {
		return "", err // not a Plandillo database yet: CheckSQLiteLayout and the first start decide
	}
	done := map[int]bool{}
	if numbered {
		if done, err = appliedMigrations(func(q string, args ...any) (*sql.Rows, error) { return db.QueryContext(ctx, q, args...) }); err != nil {
			return "", err
		}
	}
	pending := false
	for _, m := range migrations {
		pending = pending || !done[m.id]
	}
	if !pending {
		return "", nil
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".migration-backup-*") // 0600, like the daily copies
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err = f.Close(); err != nil {
		return "", err
	}
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", f.Name()); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "plandillo-before-migration-"+now.UTC().Format("20060102-150405")+".db")
	if err = os.Link(f.Name(), out); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return out, nil
}

// addSpaceSlugs gives workspaces made before addresses used slugs (/w/<id>/) their slug. The column may already be
// there: a build between the slug change and numbered migrations added it without recording a step.
func addSpaceSlugs(tx *Tx) error {
	q := "SELECT EXISTS(SELECT 1 FROM pragma_table_info('workspaces') WHERE name='slug')"
	if tx.Postgres() {
		q = "SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='workspaces' AND column_name='slug')"
	}
	var done bool
	if err := tx.QueryRow(q).Scan(&done); err != nil || done {
		return err
	}
	if _, err := tx.Exec("ALTER TABLE workspaces ADD COLUMN slug TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	rows, err := tx.Query("SELECT id,owner_user_id,name FROM workspaces ORDER BY id")
	if err != nil {
		return err
	}
	type space struct {
		id, owner int64
		name      string
	}
	var all []space
	for rows.Next() {
		var v space
		if err = rows.Scan(&v.id, &v.owner, &v.name); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, v)
	}
	_ = rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, v := range all {
		s, err := tx.SpaceSlug(v.owner, v.name)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE workspaces SET slug=? WHERE id=?", s, v.id); err != nil {
			return err
		}
	}
	_, err = tx.Exec("CREATE UNIQUE INDEX workspaces_slug ON workspaces(owner_user_id,slug)")
	return err
}

var rowidColumn = regexp.MustCompile(`(?i)\bid\s+INTEGER\s+PRIMARY\s+KEY\b`)

// autoincrementIDs stops SQLite from handing out a task or page ID again after a purge, so an old /t/<id> link, a stale
// tab or a repeated DELETE cannot reach a newer, unrelated row. PostgreSQL identity columns never reuse a value.
// AUTOINCREMENT does not change how a rowid table is stored, so the step only edits the two definitions in
// sqlite_master and bumps schema_version (sqlite.org/lang_altertable.html#otheralter). A rebuild cannot run here:
// with foreign_keys on, which a transaction cannot switch off, renaming the old table rewrites the children's
// references and dropping it cascades into notes, activity and HTML documents.
func autoincrementIDs(tx *Tx) error {
	if tx.Postgres() {
		return nil
	}
	var version int
	if err := tx.QueryRow("PRAGMA schema_version").Scan(&version); err != nil {
		return err
	}
	changed := false
	for _, table := range []string{"tasks", "pages"} {
		var ddl string
		err := tx.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&ddl)
		if errors.Is(err, sql.ErrNoRows) || err == nil && strings.Contains(strings.ToUpper(ddl), "AUTOINCREMENT") {
			continue // no table yet: the baseline creates it with AUTOINCREMENT
		} else if err != nil {
			return err
		}
		if n := len(rowidColumn.FindAllStringIndex(ddl, -1)); n != 1 {
			return fmt.Errorf("%s: found %d id columns, want 1", table, n)
		}
		if !changed {
			// AUTOINCREMENT needs sqlite_sequence, which SQLite creates only together with such a table.
			if _, err = tx.Exec("CREATE TABLE plandillo_sequence_init(id INTEGER PRIMARY KEY AUTOINCREMENT); DROP TABLE plandillo_sequence_init; PRAGMA writable_schema=ON"); err != nil {
				return err
			}
			defer func() { _, _ = tx.Exec("PRAGMA writable_schema=OFF") }() // for early returns; the success path switches it off and checks below
			changed = true
		}
		if _, err = tx.Exec("UPDATE sqlite_master SET sql=? WHERE type='table' AND name=?", rowidColumn.ReplaceAllString(ddl, "$0 AUTOINCREMENT"), table); err != nil {
			return err
		}
		// AUTOINCREMENT counts from the highest id it has recorded: start it at the highest id there is now.
		if _, err = tx.Exec("DELETE FROM sqlite_sequence WHERE name=?1; INSERT INTO sqlite_sequence(name,seq) SELECT ?1, coalesce(max(id),0) FROM "+table, table); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA schema_version=%d; PRAGMA writable_schema=OFF", version+1)); err != nil {
		return err
	}
	var n int // reloads the schema: a definition SQLite cannot parse fails the step and the transaction
	return tx.QueryRow("SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM pages)").Scan(&n)
}

// taskImagesDDL is the task_images table of the baselines (shared_sqlite.sql, shared_postgres.sql) in SQLite types.
const taskImagesDDL = `CREATE TABLE task_images (
  workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id INTEGER NOT NULL,
  content_type TEXT NOT NULL CHECK (content_type IN ('image/png','image/jpeg','image/webp')),
  size INTEGER NOT NULL,
  hash TEXT NOT NULL,
  author TEXT NOT NULL,
  created_at TEXT NOT NULL,
  data BLOB NOT NULL,
  UNIQUE(workspace_id,id),
  FOREIGN KEY(workspace_id,task_id) REFERENCES tasks(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_task_images_task ON task_images(workspace_id,task_id);
`

// addTaskImages stores screenshots and photos of tasks. Without a tasks table yet the baseline creates it.
func addTaskImages(tx *Tx) error {
	q := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='tasks')"
	if tx.Postgres() {
		q = "SELECT to_regclass('tasks') IS NOT NULL"
	}
	var tasks bool
	if err := tx.QueryRow(q).Scan(&tasks); err != nil || !tasks {
		return err
	}
	ddl := tx.db.catalogDDL(taskImagesDDL)
	if tx.Postgres() { // the usage counter of shared_postgres.sql covers every domain table
		ddl += "CREATE TRIGGER account_bytes AFTER INSERT OR UPDATE OR DELETE ON task_images FOR EACH ROW EXECUTE FUNCTION account_workspace_bytes();"
	}
	_, err := tx.Exec(ddl)
	return err
}

// addProjectRepo adds the optional Git remote of a project, which "Open in Codex" passes on. A catalog without the
// planner tables yet skips it: their baseline already has the column.
func addProjectRepo(tx *Tx) error {
	q := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='projects')"
	if tx.Postgres() {
		q = "SELECT to_regclass('projects') IS NOT NULL"
	}
	var exists bool
	if err := tx.QueryRow(q).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := tx.Exec("ALTER TABLE projects ADD COLUMN repo TEXT NOT NULL DEFAULT ''")
	return err
}

// launchDDL is the launch_requests table and the runner token index of the baselines (shared_sqlite.sql,
// shared_postgres.sql) in SQLite types.
const launchDDL = `CREATE TABLE launch_requests (
  workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id INTEGER NOT NULL,
  repo TEXT NOT NULL,
  prompt TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('queued','claimed','running','done','failed','cancelled','expired')),
  runner TEXT NOT NULL DEFAULT '',
  thread_id TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(workspace_id,id),
  FOREIGN KEY(workspace_id,task_id) REFERENCES tasks(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_launch_requests_task ON launch_requests(workspace_id,task_id,id);
CREATE UNIQUE INDEX idx_launch_requests_open ON launch_requests(workspace_id,task_id) WHERE state IN ('queued','claimed','running');
CREATE UNIQUE INDEX idx_settings_runner_token ON settings(value) WHERE key='runner_token_digest';
`

// addLaunchRequests queues "Run in Codex" for the owner's runner. Without a tasks table yet the baseline creates it.
func addLaunchRequests(tx *Tx) error {
	q := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='tasks')"
	if tx.Postgres() {
		q = "SELECT to_regclass('tasks') IS NOT NULL"
	}
	var tasks bool
	if err := tx.QueryRow(q).Scan(&tasks); err != nil || !tasks {
		return err
	}
	ddl := tx.db.catalogDDL(launchDDL)
	if tx.Postgres() { // the usage counter of shared_postgres.sql covers every domain table
		ddl += "CREATE TRIGGER account_bytes AFTER INSERT OR UPDATE OR DELETE ON launch_requests FOR EACH ROW EXECUTE FUNCTION account_workspace_bytes();"
	}
	_, err := tx.Exec(ddl)
	return err
}

// addRecoveryUnsaved marks a recovery code whose owner has not confirmed saving it. Accounts from before the step count
// as confirmed. Without an account_access table yet the auth schema creates it with the column.
func addRecoveryUnsaved(tx *Tx) error {
	q := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='account_access')"
	if tx.Postgres() {
		q = "SELECT to_regclass('account_access') IS NOT NULL"
	}
	var exists bool
	if err := tx.QueryRow(q).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := tx.Exec(tx.db.catalogDDL("ALTER TABLE account_access ADD COLUMN recovery_unsaved INTEGER NOT NULL DEFAULT 0"))
	return err
}
