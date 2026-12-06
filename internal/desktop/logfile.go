package desktop

import (
	"os"
	"path/filepath"
	"sync"
)

// logMax is the size past which the log file is rotated; a variable so tests can lower it.
var logMax int64 = 5 << 20

// LogFile is dir/logs/desktop.log, appended to. A write that would take it past logMax first moves it to
// desktop.log.1, replacing the one before it, and starts a new file, so the folder never holds more than two.
// Rotating on write rather than on open keeps a second launch of the app, which exits at once, from moving the
// live file from under the running instance.
// shortcut: a second launch whose own few lines cross the limit still rotates the live file; fine at 5 MB.
type LogFile struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

// OpenLog opens dir/logs/desktop.log for appending, creating the folder.
func OpenLog(dir string) (*LogFile, error) {
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		return nil, err
	}
	l := &LogFile{path: filepath.Join(logs, "desktop.log")}
	return l, l.open()
}

func (l *LogFile) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *LogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(p)) > logMax {
		_ = l.f.Close()
		_ = os.Rename(l.path, l.path+".1") // when this fails the same file is reopened and keeps growing
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
