package desktop

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type entry struct {
	name string
	mode os.FileMode
	body string
}

func makeZip(t *testing.T, entries ...entry) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// unsignedZip is a bundle-shaped archive made by Go: enough for the checks that run before ditto.
func unsignedZip(t *testing.T) []byte {
	return makeZip(t,
		entry{"Plandillo.app/", os.ModeDir | 0o755, ""},
		entry{"Plandillo.app/Contents/MacOS/plandillo-desktop", 0o755, "new"},
		entry{"Plandillo.app/Contents/Info.plist", 0o644, "<plist/>"},
	)
}

const plist = `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>plandillo-desktop</string><key>CFBundleIdentifier</key><string>dev.plandillo.test</string>
<key>CFBundlePackageType</key><string>APPL</string></dict></plist>`

// writeBundle writes a runnable bundle (the executable is a copy of /usr/bin/true) with marker as a resource.
func writeBundle(t *testing.T, app, marker string) {
	bin, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Skip("needs /usr/bin/true")
	}
	for name, body := range map[string][]byte{"Contents/MacOS/plandillo-desktop": bin, "Contents/Info.plist": []byte(plist), "Contents/Resources/marker": []byte(marker)} {
		p := filepath.Join(app, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func run(t *testing.T, name string, args ...string) {
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v %s", name, args, err, out)
	}
}

// releaseZip is the archive the release job makes: an ad-hoc signed bundle with an extended attribute, zipped by
// ditto, so the zip carries AppleDouble (._) entries. Skipped where ditto and codesign do not exist.
func releaseZip(t *testing.T) []byte {
	if _, err := exec.LookPath("ditto"); err != nil {
		t.Skip("ditto and codesign unpack and check the update; macOS only")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "Plandillo.app")
	writeBundle(t, app, "new")
	run(t, "xattr", "-w", "com.plandillo.test", "x", filepath.Join(app, "Contents", "Resources", "marker"))
	run(t, "codesign", "--force", "--deep", "--sign", "-", app)
	zipPath := filepath.Join(dir, updateZip)
	run(t, "ditto", "-c", "-k", "--keepParent", app, zipPath)
	zipped, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	return zipped
}

// fakeRelease serves release v1.2.3 with the given zip and checksum line and points the updater at it.
func fakeRelease(t *testing.T, zipped []byte, sum string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1.2.3/"+updateSums, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "%s  %s\n", sum, updateZip)
	})
	mux.HandleFunc("/v1.2.3/"+updateZip, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zipped) })
	serveRelease(t, mux)
}

func serveRelease(t *testing.T, h http.Handler) {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	releaseBase = srv.URL + "/"
}

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// oldApp writes the bundle the running app would be and returns its path: ad-hoc signed like a make desktop build
// (otherwise codesign would report the Apple requirement of the copied /usr/bin/true as the app's).
func oldApp(t *testing.T) string { return runningApp(t, "") }

// runningApp is oldApp with an explicit designated requirement, the way a Developer ID build carries one.
func runningApp(t *testing.T, requirement string) string {
	app := filepath.Join(t.TempDir(), "Plandillo.app")
	writeBundle(t, app, "old")
	if _, err := exec.LookPath("codesign"); err != nil {
		if requirement != "" {
			t.Skip("macOS only")
		}
		return app
	}
	args := []string{"--force", "--deep", "--sign", "-"}
	if requirement != "" {
		args = append(args, "-r", "=designated => "+requirement)
	}
	run(t, "codesign", append(args, app)...)
	return app
}

func marker(t *testing.T, app string) string {
	b, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "marker"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// siblings are the names next to the bundle: after an update, nothing but the bundle itself.
func siblings(t *testing.T, app string) []string {
	ents, err := os.ReadDir(filepath.Dir(app))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func install(app string) error { return InstallUpdate(context.Background(), "1.2.3", app) }

func TestInstallUpdateSwapsTheBundle(t *testing.T) {
	zipped := releaseZip(t)
	fakeRelease(t, zipped, sumOf(zipped))
	app := oldApp(t)
	// Leftovers of an update that was cut short: the renamed-away bundle and the hidden unpack directory.
	if err := os.WriteFile(app+".old", []byte("leftover"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(app), ".plandillo-update-stale", "Plandillo.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := install(app); err != nil {
		t.Fatal(err)
	}
	if got := marker(t, app); got != "new" {
		t.Fatalf("marker %q, want new", got)
	}
	st, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "plandillo-desktop"))
	if err != nil || st.Mode().Perm()&0o111 == 0 {
		t.Fatalf("binary not executable: %v %v", st, err)
	}
	if got := siblings(t, app); len(got) != 1 || got[0] != "Plandillo.app" {
		t.Fatalf("left behind next to the bundle: %q", got)
	}
	// ditto restores the extended attributes from the ._ entries instead of leaving them as files.
	_ = filepath.WalkDir(app, func(p string, d fs.DirEntry, _ error) error {
		if strings.HasPrefix(d.Name(), "._") {
			t.Errorf("AppleDouble file left in the bundle: %s", p)
		}
		return nil
	})
	run(t, "codesign", "--verify", "--deep", "--strict", app)
	run(t, "xattr", "-p", "com.plandillo.test", filepath.Join(app, "Contents", "Resources", "marker"))
}

// A Developer ID build carries a requirement naming its identifier and team; only a bundle meeting it may replace it.
// Ad-hoc signatures stand in for the certificate: the requirement is set explicitly, and the release fixture meets
// the first one by identifier and fails the second by team.
func TestInstallUpdateBindsToTheRunningAppsRequirement(t *testing.T) {
	zipped := releaseZip(t)
	fakeRelease(t, zipped, sumOf(zipped))
	app := runningApp(t, `identifier "dev.plandillo.test" or anchor apple`)
	if err := install(app); err != nil {
		t.Fatalf("a bundle meeting the requirement: %v", err)
	}
	if got := marker(t, app); got != "new" {
		t.Fatalf("marker %q, want new", got)
	}
	app = runningApp(t, `identifier "dev.plandillo.test" and anchor apple generic and certificate leaf[subject.OU] = "T"`)
	err := install(app)
	var refused Refused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "signature check") || !strings.Contains(err.Error(), "failed to satisfy") {
		t.Fatalf("another team's bundle: err %v, want a refused requirement", err)
	}
	if got := marker(t, app); got != "old" {
		t.Fatalf("marker %q, want old", got)
	}
	if got := siblings(t, app); len(got) != 1 {
		t.Fatalf("left behind next to the bundle: %q", got)
	}
}

func TestInstallUpdateNamesAnOldBundleItCannotRemove(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a read-only directory stops the removal on Unix only, and never for root")
	}
	app := oldApp(t)
	locked := filepath.Join(app+".old", "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	serveRelease(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("downloaded before the .old check") }))
	err := install(app)
	var refused Refused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), app+".old") || !strings.Contains(err.Error(), "Finder") {
		t.Fatalf("err %v, want Refused naming the .old bundle", err)
	}
}

func TestInstallUpdateRefusesAnUnsignedBundle(t *testing.T) {
	if _, err := exec.LookPath("ditto"); err != nil {
		t.Skip("macOS only")
	}
	zipped := unsignedZip(t)
	fakeRelease(t, zipped, sumOf(zipped))
	app := oldApp(t)
	err := install(app)
	var refused Refused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "signature check") {
		t.Fatalf("err %v, want a refused signature check", err)
	}
	if got := marker(t, app); got != "old" {
		t.Fatalf("marker %q, want old", got)
	}
	if got := siblings(t, app); len(got) != 1 {
		t.Fatalf("left behind next to the bundle: %q", got)
	}
}

func TestInstallUpdateKeepsTheOldBundleOnABadArchive(t *testing.T) {
	app := oldApp(t)
	for name, tc := range map[string]struct {
		zipped []byte
		sum    string
		want   string
	}{
		"checksum":  {unsignedZip(t), sumOf([]byte("other")), "checksum"},
		"escape":    {makeZip(t, entry{"../evil", 0o644, "x"}), "", "escapes"},
		"no bundle": {makeZip(t, entry{"README.txt", 0o644, "x"}), "", "outside the app bundle"},
		"empty":     {makeZip(t), "", "no app bundle"},
		"two":       {makeZip(t, entry{"A.app/x", 0o644, "x"}, entry{"B.app/x", 0o644, "x"}), "", "more than one bundle"},
	} {
		sum := tc.sum
		if sum == "" {
			sum = sumOf(tc.zipped)
		}
		fakeRelease(t, tc.zipped, sum)
		err := install(app)
		var refused Refused
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want Refused with %q", name, err, tc.want)
		}
		if got := marker(t, app); got != "old" {
			t.Errorf("%s: marker %q, want old", name, got)
		}
		if got := siblings(t, app); len(got) != 1 {
			t.Errorf("%s: left behind next to the bundle: %q", name, got)
		}
	}
}

func TestInstallUpdateRefusesWhatTheReleaseLacks(t *testing.T) {
	app := oldApp(t)
	var refused Refused
	for name, tc := range map[string]struct {
		h    http.Handler
		want string
	}{
		"no release": {http.NotFoundHandler(), "no app build"},
		"no zip line": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, "%s  plandillo-cli_darwin_arm64.tar.gz\n", sumOf(nil))
		}), "no app build"},
		"github down": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }), "answered 500"},
		"oversize": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("x"), 70<<10))
		}), "desktop-checksums.txt is larger than expected"},
	} {
		serveRelease(t, tc.h)
		err := install(app)
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want Refused with %q", name, err, tc.want)
		}
	}
	if got := marker(t, app); got != "old" {
		t.Fatalf("marker %q, want old", got)
	}
}

func TestInstallUpdateRefusesAFolderItCannotWrite(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "Plandillo.app")
	writeBundle(t, app, "old")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	serveRelease(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("downloaded before the folder check") }))
	err := install(app)
	var refused Refused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "Applications folder") {
		t.Fatalf("err %v, want Refused naming the Applications folder", err)
	}
}

func TestBundlePath(t *testing.T) {
	if got := BundlePath("/Applications/Plandillo.app/Contents/MacOS/plandillo-desktop"); got != "/Applications/Plandillo.app" {
		t.Fatalf("got %q", got)
	}
	if got := BundlePath("/usr/local/bin/plandillo-desktop"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestUpdateRouteValidatesTheVersion(t *testing.T) {
	var got string
	app := &App{Version: "1", Update: func(v string) error { got = v; return nil }}
	h := app.Handler()
	if rec := post(h, "/update", `{"version":"1.2.3"}`); rec.Code != 204 || got != "1.2.3" {
		t.Fatalf("ok: %d %q", rec.Code, got)
	}
	for _, bad := range []string{"v1.2.3", "1.2", "1.2.3-rc.1", "../x", ""} {
		if rec := post(h, "/update", `{"version":"`+bad+`"}`); rec.Code != 400 {
			t.Errorf("%q accepted: %d", bad, rec.Code)
		}
	}
	app.Update = func(string) error { return Refused("release v1.2.3 has no app build to install") }
	if rec := post(h, "/update", `{"version":"1.2.3"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "no app build") {
		t.Fatalf("refused: %d %s", rec.Code, rec.Body)
	}
	if b, _ := json.Marshal(app.Info()); string(b) != `{"version":"1","update":true}` {
		t.Fatalf("info %s", b)
	}
	if rec := post((&App{}).Handler(), "/update", `{"version":"1.2.3"}`); rec.Code != 404 {
		t.Fatalf("without Update: %d, want 404", rec.Code)
	}
}
