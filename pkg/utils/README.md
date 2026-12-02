# pkg/utils

Small shared utility functions and timeout constants.

## Files

| File | Role |
|------|------|
| `strings.go` | String truncation and shell-quoting helpers, and HTTP timeout constants |

## Functions

- **`TruncateSecret(s, prefixLen, suffixLen)`** — Safely displays secrets as `"sk_live_...3456"`. Returns `"***"` if too short, `"(empty)"` if empty.
- **`TruncateEnd(s, maxLen)`** — Prepares a string for one table cell: collapses whitespace runs (newlines included) to single spaces, trims, drops other control characters, then keeps at most `maxLen` runes, ending in `"..."` when cut. Counts runes, so it never splits a multi-byte character. Minimum `maxLen` is 4.
- **`ShellSingleQuote(s)`** — Wraps `s` in POSIX single quotes (embedded quotes become `'\''`) so a shell passes it as one verbatim word. Used for the Cursor commit/PR rewrites and the `--config-dir` baked into skill commands.

## Constants

| Constant | Value | Usage |
|----------|-------|-------|
| `DefaultHTTPTimeout` | 30s | API calls (auth validation, sync uploads) |

## When to Add Here vs. Elsewhere

Add a function here only if it's truly generic and reused by multiple packages. Package-specific helpers belong in their package. If in doubt, keep it local — you can always extract later.

## Dependencies

**Uses:** standard library only

**Used by:** `cmd/`, `pkg/sync/`, `pkg/config/`
