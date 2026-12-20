package timetracking

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"ledger/internal/apperr"
)

// MaxDuration is the longest time, in seconds, that can be typed in. A timer
// left running can exceed it until the user fixes the entry.
const MaxDuration = 24 * 60 * 60

var (
	hoursRe   = regexp.MustCompile(`^(\d{0,2})(?:\.(\d{1,4}))?$`)
	clockRe   = regexp.MustCompile(`^(\d{1,2}):([0-5]\d)(?::([0-5]\d))?$`)
	minutesRe = regexp.MustCompile(`^(\d{1,4})m$`)

	errDuration = apperr.Invalid("Enter a duration such as 1.5, 1:30 or 90m.")
)

// ParseDuration reads "1.5" (hours), "1:30", "1:30:15" or "90m" into seconds.
func ParseDuration(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	num := func(v string) int64 {
		n, _ := strconv.ParseInt(v, 10, 64) // the regexps allow only a few digits
		return n
	}
	var secs int64
	if m := clockRe.FindStringSubmatch(s); m != nil {
		secs = num(m[1])*3600 + num(m[2])*60 + num(m[3])
	} else if m := minutesRe.FindStringSubmatch(s); m != nil {
		secs = num(m[1]) * 60
	} else if m := hoursRe.FindStringSubmatch(s); m != nil && m[1]+m[2] != "" {
		scale := int64(1)
		for range m[2] {
			scale *= 10
		}
		secs = num(m[1])*3600 + (num(m[2])*3600+scale/2)/scale
	} else {
		return 0, errDuration
	}
	if secs > MaxDuration {
		return 0, apperr.Invalid("Duration cannot be over 24 hours.")
	}
	return secs, nil
}

// FormatDuration writes seconds as "1:30", or "1:30:15" when there are spare
// seconds, so that saving an unchanged form does not alter the entry.
func FormatDuration(secs int64) string {
	out := fmt.Sprintf("%d:%02d", secs/3600, secs%3600/60)
	if s := secs % 60; s != 0 {
		out += fmt.Sprintf(":%02d", s)
	}
	return out
}
