package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogFileRotatesOnWrite(t *testing.T) {
	defer func(m int64) { logMax = m }(logMax)
	logMax = 100
	dir := t.TempDir()
	l, err := OpenLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	first, second := strings.Repeat("a", 60)+"\n", strings.Repeat("b", 60)+"\n"
	for _, s := range []string{first, second} {
		if _, err := l.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	live, _ := os.ReadFile(filepath.Join(dir, "logs", "desktop.log"))
	old, _ := os.ReadFile(filepath.Join(dir, "logs", "desktop.log.1"))
	if string(live) != second || string(old) != first {
		t.Fatalf("live %q, rotated %q", live, old)
	}
	// Reopening appends and remembers the size, so the next overflow rotates again.
	_ = l.Close()
	if l, err = OpenLog(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Write([]byte(first)); err != nil {
		t.Fatal(err)
	}
	if old, _ = os.ReadFile(filepath.Join(dir, "logs", "desktop.log.1")); string(old) != second {
		t.Fatalf("second rotation kept %q", old)
	}
}
