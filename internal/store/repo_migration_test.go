package store

import (
	"os"
	"path/filepath"
	"testing"

	"plandillo/internal/testutil"
)

// A database from before migration 5 gains the project repository column on the next start and keeps its projects.
func TestProjectRepoMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	open := func() (*Store, error) { return Open(path) }
	if os.Getenv("PLANDILLO_TEST_POSTGRES_DSN") != "" {
		dsn := testutil.PostgresDSN(t)
		open = func() (*Store, error) { return OpenPostgres(dsn, 1) }
	}
	s, err := open()
	if err != nil {
		t.Fatal(err)
	}
	err = s.WithTx(t.Context(), func(tx *Tx) error {
		_, err := tx.InsertProject(Project{Slug: "old", Key: "OLD", Name: "Old", Icon: "board", Color: "#2D5CC9", Repo: "https://github.com/a/b"})
		return err
	})
	if err == nil {
		_, err = s.db.Exec("ALTER TABLE projects DROP COLUMN repo")
	}
	if err == nil {
		_, err = s.db.Exec("DELETE FROM plandillo_migrations WHERE id=5")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}

	if s, err = open(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var p Project
	err = s.WithTx(t.Context(), func(tx *Tx) error {
		if p, err = tx.GetProjectBySlug("old"); err != nil {
			return err
		}
		p.Repo = "git@host:a/b"
		if err = tx.UpdateProject(p); err != nil {
			return err
		}
		p, err = tx.GetProject(p.ID)
		return err
	})
	if err != nil || p.Name != "Old" || p.Repo != "git@host:a/b" {
		t.Fatalf("project after the step %+v, %v", p, err)
	}
}
