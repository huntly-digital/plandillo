package desktop

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The release job (desktop-macos in release.yml) uploads these two files to a signed release; the updater finds
// them by name. A release without them has no app build to install.
const (
	updateZip  = "Plandillo-macos.zip"
	updateSums = "desktop-checksums.txt"
	updateMax  = 512 << 20
)

var (
	releaseBase    = "https://github.com/huntly-digital/plandillo/releases/download/" // tests point it at a fake release
	updateClient   = &http.Client{Timeout: 10 * time.Minute}
	releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// BundlePath is the .app bundle the executable runs from, or "" when it runs from a plain file (a terminal build),
// which the updater cannot replace.
func BundlePath(exe string) string {
	i := strings.Index(exe, ".app/Contents/MacOS/")
	if i < 0 {
		return ""
	}
	return exe[:i+len(".app")]
}

// InstallUpdate replaces the bundle at app with the one of release version (1.2.3, as the /update route checked it):
// it downloads the zip, checks it against the release's checksum file, unpacks it next to the bundle, checks the
// code signature and swaps the two. The running process keeps its open files; the caller relaunches the app. Every
// failure is a Refused error: the page shows its text, and each says what to do.
// shortcut: macOS only (ditto, codesign, one bundle format); Windows and Linux need their own unpacker and check.
func InstallUpdate(ctx context.Context, version, app string) error {
	// Leftovers of a run that was cut short: the hidden unpack directory and the bundle renamed away. A .old that
	// stays (files owned by another user) would make the swap fail with a bare rename error, so it is named now.
	dir := filepath.Dir(app)
	stale, _ := filepath.Glob(filepath.Join(dir, ".plandillo-update-*"))
	for _, p := range stale {
		_ = os.RemoveAll(p)
	}
	old := app + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Lstat(old); err == nil {
		return refuse("an earlier update left %s and Plandillo cannot remove it: delete it in Finder (as an administrator) and try again", old)
	}
	// Unpacked next to the bundle, so the swap is two renames on one volume. Made first: a folder the app cannot
	// write to (a non-administrator's /Applications, the read-only mount macOS runs a quarantined download from)
	// should fail before the download, not after it.
	tmp, err := os.MkdirTemp(dir, ".plandillo-update-")
	if err != nil {
		return refuse("Plandillo cannot write next to %s (%v): move the app to your Applications folder with Finder, or update it as an administrator", app, err)
	}
	defer os.RemoveAll(tmp)
	base := releaseBase + "v" + version + "/"
	sums, err := fetch(ctx, base+updateSums, 1<<16)
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == updateZip {
			want = f[0]
		}
	}
	if want == "" {
		return refuse("release v%s has no app build to install", version)
	}
	zipped, err := fetch(ctx, base+updateZip, updateMax)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(zipped); hex.EncodeToString(sum[:]) != want {
		return refuse("%s of release v%s does not match its checksum: try again later", updateZip, version)
	}
	bundle, err := unzip(zipped, tmp)
	if err != nil {
		return refuse("unpack the update: %v", err)
	}
	if err := verifySignature(ctx, app, bundle); err != nil {
		return err
	}
	if err := os.Rename(app, old); err != nil {
		return refuse("replace %s: %v", app, err)
	}
	if err := os.Rename(bundle, app); err != nil {
		_ = os.Rename(old, app)
		return refuse("replace %s: %v", app, err)
	}
	if err := os.RemoveAll(old); err != nil {
		slog.Warn("the previous app bundle was not removed", "path", old, "err", err)
	}
	return nil
}

func refuse(format string, args ...any) Refused { return Refused(fmt.Sprintf(format, args...)) }

// fetch downloads url, up to max bytes; 404 means the release has no such file.
func fetch(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, refuse("download the update: %v", err)
	}
	res, err := updateClient.Do(req)
	if err != nil {
		return nil, refuse("download the update: %v", err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, refuse("the release has no app build to install")
	case res.StatusCode != http.StatusOK:
		return nil, refuse("download the update: GitHub answered %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, refuse("download the update: %v", err)
	}
	if int64(len(b)) > max {
		return nil, refuse("download the update: %s is larger than expected, try again later", path.Base(url))
	}
	return b, nil
}

// unzip unpacks the archive into dir and returns the one .app bundle it holds. ditto does the unpacking: the zip
// comes from ditto too (release.yml) and holds the extended attributes as AppleDouble (._) entries, which
// archive/zip would leave behind as files and so break the bundle's code signature.
func unzip(zipped []byte, dir string) (string, error) {
	top, err := bundleName(zipped)
	if err != nil {
		return "", err
	}
	zipPath := filepath.Join(dir, updateZip)
	if err := os.WriteFile(zipPath, zipped, 0o600); err != nil {
		return "", err
	}
	if out, err := exec.Command("ditto", "-x", "-k", zipPath, dir).CombinedOutput(); err != nil {
		return "", fmt.Errorf("ditto: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := os.Remove(zipPath); err != nil {
		return "", err
	}
	return filepath.Join(dir, top), nil
}

// bundleName checks every entry before anything is written: all inside one top-level .app directory, none
// escaping it. The zip is from the release, but the checksum file of a tampered release matches its tampered zip.
func bundleName(zipped []byte) (string, error) {
	r, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		return "", err
	}
	top := ""
	for _, f := range r.File {
		name := path.Clean(f.Name)
		if strings.HasPrefix(name, "__MACOSX/") || name == "__MACOSX" {
			continue
		}
		if name == "." || name == ".." || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") {
			return "", fmt.Errorf("entry %q escapes the archive", f.Name)
		}
		first, _, _ := strings.Cut(name, "/")
		if !strings.HasSuffix(first, ".app") {
			return "", fmt.Errorf("entry %q is outside the app bundle", f.Name)
		}
		if top == "" {
			top = first
		} else if first != top {
			return "", fmt.Errorf("the archive holds more than one bundle")
		}
	}
	if top == "" {
		return "", fmt.Errorf("the archive holds no app bundle")
	}
	return top, nil
}

// verifySignature checks the unpacked bundle with codesign: a valid, strict signature, and when the running app
// carries a Developer ID, the same designated requirement (identifier and team), so only the maintainer's build
// replaces it. The checksum proves the download arrived intact; this proves who built it. An ad-hoc build (make
// desktop) has only a cdhash requirement, which no other build meets, so it accepts any validly signed bundle.
func verifySignature(ctx context.Context, running, bundle string) error {
	args := []string{"--verify", "--deep", "--strict"}
	if req := designatedRequirement(ctx, running); strings.Contains(req, "anchor") {
		args = append(args, "-R", "="+req) // a bare -R argument is a file path to codesign; "=" marks requirement text
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/codesign", append(args, bundle)...).CombinedOutput(); err != nil {
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return refuse("the downloaded app failed the signature check, so it was not installed: try again later or download the release yourself (codesign: %s)", first)
	}
	return nil
}

func designatedRequirement(ctx context.Context, app string) string {
	out, _ := exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "-r-", app).CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		// "# designated => …" when the signer did not set one and codesign derived it, the usual case.
		if req, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(line), "# "), "designated => "); ok {
			return strings.TrimSpace(req)
		}
	}
	return ""
}
