package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// A database made with the baseline from before migration 3 (task and page ids without AUTOINCREMENT) keeps its rows,
// children, indexes, triggers and search after the step, and from then on never reuses a purged id.
func TestOldBaselineMigratesToAutoincrementIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	baseline := sharedSQLite
	old := strings.Replace(sharedSQLite, "id             INTEGER PRIMARY KEY AUTOINCREMENT,", "id             INTEGER PRIMARY KEY,", 1)
	old = strings.Replace(old, "id         INTEGER PRIMARY KEY AUTOINCREMENT,\n  project_id INTEGER NOT NULL,\n  parent_id", "id         INTEGER PRIMARY KEY,\n  project_id INTEGER NOT NULL,\n  parent_id", 1)
	if old == baseline || strings.Count(old, "AUTOINCREMENT") != strings.Count(baseline, "AUTOINCREMENT")-2 {
		t.Fatal("could not rebuild the old baseline from shared_sqlite.sql")
	}
	sharedSQLite = old
	s, err := Open(path)
	sharedSQLite = baseline
	if err != nil {
		t.Fatal(err)
	}
	w := s.workspaceID
	_, err = s.db.Exec(`DELETE FROM plandillo_migrations WHERE id=3;
INSERT INTO projects(workspace_id,id,slug,key,name,position) VALUES (?1,1,'old','QA','Old',1);
INSERT INTO statuses(workspace_id,id,project_id,key,name,color,category,position) VALUES (?1,1,1,'todo','Todo','blue','todo',1);
INSERT INTO tasks(workspace_id,id,project_id,number,title,description_md,status_id,position) VALUES
  (?1,1,1,1,'Parent','findable walrus',1,1),(?1,2,1,2,'Child','',1,2),(?1,3,1,3,'Highest','',1,3);
UPDATE tasks SET parent_id=1 WHERE id=2;
UPDATE tasks SET deleted_at='2026-01-01T00:00:00Z' WHERE id=3;
INSERT INTO notes(workspace_id,task_id,body_md) VALUES (?1,2,'kept note');
INSERT INTO activity(workspace_id,task_id,project_id,action) VALUES (?1,2,1,'created');
INSERT INTO issue_reports(workspace_id,issue_id,fingerprint) VALUES (?1,2,'fp');
INSERT INTO pages(workspace_id,id,project_id,title,title_key,position) VALUES (?1,1,1,'Root','root',1),(?1,2,1,'Leaf','leaf',2);
UPDATE pages SET parent_id=1 WHERE id=2;
INSERT INTO html_documents(workspace_id,task_id,title,title_key) VALUES (?1,2,'Doc','doc');
INSERT INTO html_documents(workspace_id,page_id,title,title_key) VALUES (?1,2,'Page doc','page doc');`, w)
	if err != nil {
		t.Fatal(err)
	}
	schema := func() string {
		var out string
		if err := s.db.QueryRow("SELECT group_concat(type||' '||name, ', ') FROM (SELECT type,name FROM sqlite_master WHERE tbl_name IN ('tasks','pages') ORDER BY type,name)").Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := schema()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if after := schema(); after != before {
		t.Fatalf("indexes and triggers changed:\n%s\n%s", before, after)
	}
	var ddl string
	if err = s.db.QueryRow("PRAGMA integrity_check").Scan(&ddl); err != nil || ddl != "ok" {
		t.Fatalf("integrity_check %q %v", ddl, err)
	}
	for _, table := range []string{"tasks", "pages"} {
		if err = s.db.QueryRow("SELECT sql FROM sqlite_master WHERE name=?", table).Scan(&ddl); err != nil || !strings.Contains(ddl, "AUTOINCREMENT") {
			t.Fatalf("%s not rebuilt: %q %v", table, ddl, err)
		}
	}
	var got string
	err = s.db.QueryRow(`SELECT
 (SELECT group_concat(id||':'||coalesce(parent_id,'-')||':'||title, ' ') FROM (SELECT * FROM tasks ORDER BY id)) || ' | ' ||
 (SELECT group_concat(id||':'||coalesce(parent_id,'-')||':'||title, ' ') FROM (SELECT * FROM pages ORDER BY id)) || ' | ' ||
 (SELECT count(*) FROM notes) || (SELECT count(*) FROM activity) || (SELECT count(*) FROM issue_reports) || (SELECT count(*) FROM html_documents) || ' | ' ||
 (SELECT group_concat(rowid) FROM tasks_fts WHERE tasks_fts MATCH 'walrus')`).Scan(&got)
	if want := "1:-:Parent 2:1:Child 3:-:Highest | 1:-:Root 2:1:Leaf | 1112 | 1"; err != nil || got != want {
		t.Fatalf("rows after migration %q %v, want %q", got, err, want)
	}
	var fk int
	if err = s.db.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&fk); err != nil || fk != 0 {
		t.Fatalf("foreign key violations %d %v", fk, err)
	}

	// The search triggers came back, and the purged ids stay taken.
	err = s.WithTx(t.Context(), func(tx *Tx) error {
		if _, err := tx.Purge(); err != nil {
			return err
		}
		if err := tx.DeletePage(2); err != nil {
			return err
		}
		_, err := tx.tx.Exec(`INSERT INTO tasks(workspace_id,project_id,number,title,status_id,position) VALUES (:workspace,1,4,'New otter',1,4);
INSERT INTO pages(workspace_id,project_id,title,title_key,position) VALUES (:workspace,1,'New','new',3)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow(`SELECT (SELECT max(id) FROM tasks)||' '||(SELECT max(id) FROM pages)||' '||(SELECT group_concat(rowid) FROM tasks_fts WHERE tasks_fts MATCH 'otter')`).Scan(&got); err != nil || got != "4 3 4" {
		t.Fatalf("new task id, page id, search hit = %q %v, want \"4 3 4\"", got, err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal("restart after the step:", err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
}
