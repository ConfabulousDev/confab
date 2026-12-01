package cmd

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/ConfabulousDev/confab/pkg/provider"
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

// scanAndFilterSessions returns the provider's sessions, optionally limited to
// those active (last modified) within the --since window, sorted most-recent
// first.
func scanAndFilterSessions(p provider.Provider, since string) ([]provider.SessionInfo, error) {
	window, err := parseSince(since)
	if err != nil {
		return nil, err
	}

	sessions, err := p.ScanSessions()
	if err != nil {
		return nil, fmt.Errorf("failed to scan sessions: %w", err)
	}

	if len(sessions) == 0 {
		return nil, nil
	}

	if window > 0 {
		cutoff := time.Now().Add(-window)
		var filtered []provider.SessionInfo
		for _, s := range sessions {
			if s.ModTime.After(cutoff) {
				filtered = append(filtered, s)
			}
		}
		sessions = filtered
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].ModTime.After(sessions[j].ModTime)
	})

	return sessions, nil
}
