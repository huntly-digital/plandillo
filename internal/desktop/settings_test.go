package desktop

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	_ "time/tzdata" // the DST case below needs a real zone on every CI runner
)

func TestSettingsRoundTripAndRepair(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested") // Save creates the folder
	s, err := LoadSettings(dir)
	if err != nil || s != DefaultSettings() {
		t.Fatalf("fresh install: %+v %v", s, err)
	}
	s = Settings{Mode: "remote", RemoteURL: "https://plan.example.com", Port: 7778, Window: &Rect{1, 2, 300, 400}, Morning: "09:30"}
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSettings(dir)
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("reloaded %+v (%v), want %+v", got, err, s)
	}
	path := filepath.Join(dir, settingsFile)
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = LoadSettings(dir); err == nil || got != DefaultSettings() {
		t.Fatalf("broken file: %+v %v", got, err)
	}
	// Remote mode without an address and a malformed morning time are repaired, not rejected.
	if err := os.WriteFile(path, []byte(`{"mode":"remote","morning":"9am","notifications":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = LoadSettings(dir); err != nil || got.Mode != "local" || got.Morning != "" || got.Notifications {
		t.Fatalf("repaired %+v %v", got, err)
	}
}

func TestNextMorningKeepsTheLocalTimeAcrossAClockChange(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Kyiv")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 28, 10, 0, 0, 0, loc) // the clocks go forward the next night
	next, ok := NextMorning(now, "09:00")
	if !ok || !next.Equal(time.Date(2026, 3, 29, 9, 0, 0, 0, loc)) || next.Sub(now) != 22*time.Hour {
		t.Fatalf("tomorrow 09:00 = %v (%v later), ok=%v", next, next.Sub(now), ok)
	}
	if next, ok = NextMorning(now, "10:30"); !ok || !next.Equal(time.Date(2026, 3, 28, 10, 30, 0, 0, loc)) {
		t.Fatalf("today 10:30 = %v", next)
	}
	if next, ok = NextMorning(now, "10:00"); !ok || next.Day() != 29 { // exactly now is not after now
		t.Fatalf("10:00 at 10:00 = %v", next)
	}
	for _, bad := range []string{"", "9am", "24:00", "09:60"} {
		if _, ok := NextMorning(now, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if !ValidMorning("") || !ValidMorning("23:59") || ValidMorning("24:00") {
		t.Fatal("ValidMorning")
	}
}
