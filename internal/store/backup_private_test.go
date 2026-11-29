package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPrivateSQLiteAndPublishedBackup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	dbPath := filepath.Join(dir, "project ?#&.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm", dir} {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm()&0077 != 0 {
			t.Fatalf("private file %s, stat %v", filepath.Base(path), err)
		}
	}
	now := time.Now()
	backup, err := s.Backup(filepath.Join(root, "copies"), 2, now)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0600 || info.Size() == 0 {
		t.Fatal("invalid private backup", err)
	}
	restored, err := Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err = restored.Close(); err != nil {
		t.Fatal(err)
	}
	if again, err := s.Backup(filepath.Dir(backup), 2, now); err != nil || again != backup {
		t.Fatal("repeated backup", err)
	}
}

// Copies taken before a migration share the directory but never take a rotation slot,
// so the snapshot just written survives however many of them there are.
func TestBackupRotationSkipsMigrationCopies(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	copies := filepath.Join(dir, "copies")
	if err := os.MkdirAll(copies, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plandillo-before-migration-20261101-100000.db", "plandillo-before-migration-20261102-100000.db"} {
		if err := os.WriteFile(filepath.Join(copies, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 11, 29, 3, 0, 0, 0, time.UTC)
	var newest string
	for i := range 3 {
		if newest, err = s.Backup(copies, 2, day.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(newest); err != nil {
		t.Fatalf("the snapshot just written was rotated away: %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(copies, "plandillo-*.db"))
	if len(left) != 4 { // two migration copies + the two newest snapshots
		t.Fatalf("left %v, want 2 migration copies and 2 snapshots", left)
	}
}
