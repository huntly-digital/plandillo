package store

import (
	"path/filepath"
	"testing"
)

// A database from before migration 6 gets launch_requests on the next start: one open launch per task, and the
// launches go with their task.
func TestOldDatabaseGetsLaunchRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP TABLE launch_requests; DROP INDEX idx_settings_runner_token; DELETE FROM plandillo_migrations WHERE id=6"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	err = s.WithTx(t.Context(), func(tx *Tx) error {
		if _, err := tx.tx.Exec(`INSERT INTO projects(workspace_id,id,slug,key,name,position) VALUES (:workspace,1,'old','QA','Old',1);
INSERT INTO statuses(workspace_id,id,project_id,key,name,color,category,position) VALUES (:workspace,1,1,'todo','Todo','blue','todo',1);
INSERT INTO tasks(workspace_id,id,project_id,number,title,status_id,position) VALUES (:workspace,1,1,1,'Bug',1,1)`); err != nil {
			return err
		}
		l := Launch{TaskID: 1, Repo: "https://github.com/a/b", Prompt: "go", State: "queued", CreatedAt: "2026-01-01", UpdatedAt: "2026-01-01"}
		if err := tx.InsertLaunch(&l); err != nil {
			return err
		}
		if got, err := tx.LatestLaunch(1); err != nil || got.Task != "QA-01" || got.Prompt != "go" {
			t.Errorf("read back: %+v %v", got, err)
		}
		dup := l
		if err := tx.InsertLaunch(&dup); err == nil {
			t.Error("a second open launch of the task was accepted")
		}
		_, err := tx.tx.Exec("DELETE FROM tasks WHERE workspace_id=:workspace")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM launch_requests").Scan(&n); err != nil || n != 0 {
		t.Fatalf("launches left after their task: %d %v", n, err)
	}
}
