package desktop

import "time"

// ValidMorning reports whether s is a time of day as HH:MM (24-hour clock) or empty, meaning no morning summary.
func ValidMorning(s string) bool {
	_, _, ok := parseHHMM(s)
	return s == "" || ok
}

func parseHHMM(s string) (h, m int, ok bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour(), t.Minute(), err == nil
}

// NextMorning is the first wall-clock time hhmm after now, today or tomorrow, in now's location. It is built from
// the date rather than by adding 24 hours, so a clock change in between keeps the summary at the same local time.
func NextMorning(now time.Time, hhmm string) (time.Time, bool) {
	h, m, ok := parseHHMM(hhmm)
	if !ok {
		return time.Time{}, false
	}
	y, mo, d := now.Date()
	next := time.Date(y, mo, d, h, m, 0, 0, now.Location())
	if !next.After(now) {
		next = time.Date(y, mo, d+1, h, m, 0, 0, now.Location())
	}
	return next, true
}
