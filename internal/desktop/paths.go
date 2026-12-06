package desktop

import (
	"os"
	"path/filepath"
	"runtime"
)

// DataDir is where the desktop application keeps its database, backups, settings and logs: the platform's
// per-user application data folder.
func DataDir() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "Application Support", "Plandillo"), err
	case "windows":
		if d := os.Getenv("LocalAppData"); d != "" {
			return filepath.Join(d, "Plandillo"), nil
		}
		dir, err := os.UserConfigDir()
		return filepath.Join(dir, "Plandillo"), err
	default:
		if d := os.Getenv("XDG_DATA_HOME"); d != "" {
			return filepath.Join(d, "plandillo"), nil
		}
		home, err := os.UserHomeDir()
		return filepath.Join(home, ".local", "share", "plandillo"), err
	}
}
