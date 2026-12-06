package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"plandillo/internal/atomicfile"
)

// Settings is settings.json in the data directory: what the desktop application remembers between runs.
type Settings struct {
	Mode          string `json:"mode"`                 // "local": the embedded server; "remote": the installation at RemoteURL
	RemoteURL     string `json:"remote_url,omitempty"` // origin of the remote installation
	Port          int    `json:"port,omitempty"`       // the port the embedded server got last time
	Window        *Rect  `json:"window,omitempty"`     // last window frame; nil: the default, centred
	Notifications bool   `json:"notifications"`        // system notifications and the dock badge
	Morning       string `json:"morning,omitempty"`    // local time (HH:MM) of the morning summary; empty: none
}

// Rect is a window frame in screen points.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

const settingsFile = "settings.json"

// DefaultSettings is a fresh installation: the local board, notifications on, no morning summary.
func DefaultSettings() Settings { return Settings{Mode: "local", Notifications: true} }

// LoadSettings reads dir/settings.json. A missing file is the defaults; an unreadable one is the defaults and the
// error, so the app still starts and the caller can log what it ignored.
func LoadSettings(dir string) (Settings, error) {
	s := DefaultSettings()
	b, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		return DefaultSettings(), fmt.Errorf("settings: %w", err)
	}
	if s.Mode != "remote" || s.RemoteURL == "" {
		s.Mode = "local"
	}
	if !ValidMorning(s.Morning) {
		s.Morning = ""
	}
	return s, nil
}

// Save writes dir/settings.json, creating dir.
func (s Settings) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, settingsFile), b, 0o600)
}
