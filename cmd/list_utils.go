package cmd

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"
)

// sinceRe matches a --since value: a whole number followed by one unit.
var sinceRe = regexp.MustCompile(`^(\d+)([wdhm])$`)

// sinceUnits maps each --since unit to its length.
var sinceUnits = map[string]time.Duration{
	"w": 7 * 24 * time.Hour,
	"d": 24 * time.Hour,
	"h": time.Hour,
	"m": time.Minute,
}

// parseSince parses a --since value like "2w", "5d", "12h" or "30m" into the
// look-back window. An empty string returns 0 (no filter).
func parseSince(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}

	invalid := fmt.Errorf("invalid --since value: %s (use e.g. 2w, 5d, 12h, 30m)", s)
	matches := sinceRe.FindStringSubmatch(s)
	if matches == nil {
		return 0, invalid
	}
	unit := sinceUnits[matches[2]]
	value, err := strconv.ParseInt(matches[1], 10, 64)
	// Zero would silently disable the filter; too large overflows Duration.
	if err != nil || value == 0 || value > math.MaxInt64/int64(unit) {
		return 0, invalid
	}
	return time.Duration(value) * unit, nil
}
