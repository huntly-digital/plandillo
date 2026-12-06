package desktop

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// SystemLang is the language of the desktop app's own texts (menus, dialogs, notifications): ru, uk or en, the
// first of the system's preferred languages that the app has.
func SystemLang() string {
	if runtime.GOOS == "darwin" { // GUI apps get no LANG; the preference list is ("ru-UA", "en-US")
		if out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
			return langFrom(strings.FieldsFunc(string(out), func(r rune) bool { return strings.ContainsRune("(),\" \n\t", r) }))
		}
	}
	for _, v := range []string{os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")} {
		if v != "" {
			return langFrom([]string{v})
		}
	}
	return "en"
}

// langFrom picks the first supported language of prefs ("ru-UA", "uk_UA.UTF-8", "en-US"); English otherwise.
func langFrom(prefs []string) string {
	for _, p := range prefs {
		switch strings.ToLower(strings.SplitN(strings.ReplaceAll(p, "_", "-"), "-", 2)[0]) {
		case "ru", "uk", "en":
			return strings.ToLower(p[:2])
		}
	}
	return "en"
}
