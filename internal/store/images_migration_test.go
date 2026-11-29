package store

import (
	"path/filepath"
	"testing"
)

// A database from before migration 4 gets the task_images table on the next start, and the image goes with its task.
func TestOldDatabaseGetsTaskImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP TABLE task_images; DELETE FROM plandillo_migrations WHERE id=4"); err != nil {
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
		m := TaskImage{TaskID: 1, ContentType: "image/png", Size: 1, Hash: "h", Author: "denis", CreatedAt: "2026-01-01", Data: []byte{1}}
		if err := tx.InsertTaskImage(&m); err != nil {
			return err
		}
		_, err := tx.tx.Exec("DELETE FROM tasks WHERE workspace_id=:workspace")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM task_images").Scan(&n); err != nil || n != 0 {
		t.Fatalf("images left after their task: %d %v", n, err)
	}
}
