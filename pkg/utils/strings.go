package utils

import (
	"strings"
	"time"
	"unicode"
)

// TruncateSecret safely truncates a secret string for display.
// Returns a string like "abc123...wxyz" showing prefix and suffix.
// If the string is too short, or prefixLen/suffixLen are negative,
// returns a masked version rather than panicking on an out-of-range slice.
func TruncateSecret(s string, prefixLen, suffixLen int) string {
	minLen := prefixLen + suffixLen
	if prefixLen < 0 || suffixLen < 0 || len(s) < minLen {
		// Too short or invalid lengths - mask it entirely.
		if len(s) == 0 {
			return "(empty)"
		}
		return "***"
	}
	return s[:prefixLen] + "..." + s[len(s)-suffixLen:]
}

// TruncateEnd prepares a string for one table cell: it collapses every run
// of whitespace (including newlines) to a single space, trims the ends, drops
// other control characters, and then keeps at most maxLen runes, ending in
// "..." when it had to cut. It counts runes, not bytes, so it never splits a
// multi-byte character. maxLen below 4 is treated as 4.
func TruncateEnd(s string, maxLen int) string {
	if maxLen < 4 {
		maxLen = 4
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen-3]) + "..."
}

// HTTP client timeouts
const (
	// DefaultHTTPTimeout is used for API calls (validation, sync uploads, etc.)
	DefaultHTTPTimeout = 30 * time.Second
)

// ShellSingleQuote wraps s in POSIX single quotes so a shell passes it through
// verbatim as one word. Each embedded single quote closes the quoted run,
// adds a backslash-escaped quote, and reopens it.
func ShellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
