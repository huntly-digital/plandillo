package desktop

import "testing"

func TestLangFromTakesTheFirstSupportedPreference(t *testing.T) {
	for _, tc := range []struct {
		prefs []string
		want  string
	}{
		{[]string{"de-DE", "uk-UA", "en-US"}, "uk"},
		{[]string{"ru"}, "ru"},
		{[]string{"uk_UA.UTF-8"}, "uk"},
		{[]string{"en-GB"}, "en"},
		{[]string{"C.UTF-8"}, "en"},
		{nil, "en"},
	} {
		if got := langFrom(tc.prefs); got != tc.want {
			t.Errorf("%q: %s, want %s", tc.prefs, got, tc.want)
		}
	}
}
