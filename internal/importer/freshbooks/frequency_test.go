package freshbooks

import "testing"

// FreshBooks' API writes recurrence as short codes: "m", "y", "2w", "3m".
func TestFrequencyShortCodes(t *testing.T) {
	for in, want := range map[string]struct {
		unit string
		n    int
	}{
		"w": {"weekly", 1}, "2w": {"weekly", 2}, "m": {"monthly", 1}, "3m": {"monthly", 3},
		"6m": {"monthly", 6}, "y": {"yearly", 1}, "2y": {"yearly", 2}, "M": {"monthly", 1},
	} {
		unit, n, err := frequency(in)
		if err != nil || unit != want.unit || n != want.n {
			t.Errorf("%q: got %s %d %v, want %s %d", in, unit, n, err, want.unit, want.n)
		}
	}
	for _, in := range []string{"", "d", "0m", "m2", "x", "1001m"} {
		if _, _, err := frequency(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

// In the real data every entry has active=true; "running" is timer.is_running.
func TestTimeSkipReason(t *testing.T) {
	for name, tc := range map[string]struct {
		rec  timeRec
		want string
	}{
		"normal":   {timeRec{Active: true, Timer: &timerRec{IsRunning: false}}, ""},
		"no timer": {timeRec{Active: true}, ""},
		"running":  {timeRec{Active: true, Timer: &timerRec{IsRunning: true}}, "running timer"},
		"inactive": {timeRec{Active: false}, "inactive"},
		"internal": {timeRec{Active: true, Internal: true}, "internal time"},
	} {
		if got := tc.rec.skipReason(); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
