package provider

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/types"
)

// maxLinesForExtraction caps how many transcript lines ExtractMetadata
// reads before giving up. Summary and first user message normally appear
// in the first handful of lines; capping keeps the scan-time cost bounded
// for both Claude and Codex.
const maxLinesForExtraction = 50

// readHeadLines reads up to maxLinesForExtraction JSONL lines from the
// start of path. Errors (open or scan) degrade to (nil, err); callers
// that tolerate missing files can ignore err and use the empty slice.
func readHeadLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := types.NewJSONLScanner(f)
	lines := make([]string, 0, maxLinesForExtraction)
	for scanner.Scan() && len(lines) < maxLinesForExtraction {
		lines = append(lines, scanner.Text())
	}
	return lines, scanner.Err()
}

// headMetadata reads the head of path and applies extract. Open failures
// yield empty metadata; scan errors log a Warn and still parse what was read.
func headMetadata(path string, extract func([]string) SessionMetadata) SessionMetadata {
	lines, err := readHeadLines(path)
	if err != nil && lines != nil {
		logger.Warn("Error reading transcript %s during metadata extraction: %v", path, err)
	}
	return extract(lines)
}

// sessionFile is one transcript candidate found by walkSessionFiles.
type sessionFile struct {
	id, path string
	d        os.DirEntry
}

// walkSessionFiles walks root and returns every file idOf accepts, in WalkDir
// (lexical) order. It never reads file content. A missing root returns nil
// with no warning. Per-path access errors are logged, collected, and reported
// once to stderr via reportSkippedPaths(op), where op is "scan" or "search".
func walkSessionFiles(root, op string, idOf func(path string, d os.DirEntry) (string, bool)) []sessionFile {
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var files []sessionFile
	var skippedPaths []string
	// The callback never returns an error, so neither does WalkDir.
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			logger.Warn("Failed to access path during %s: %s: %v", op, path, err)
			skippedPaths = append(skippedPaths, path)
			return nil
		}
		if id, ok := idOf(path, d); ok {
			files = append(files, sessionFile{id: id, path: path, d: d})
		}
		return nil
	})
	reportSkippedPaths(skippedPaths, op)
	return files
}

// findSessionFile resolves a full or partial session ID to the one file under
// root whose idOf-derived ID has that prefix. It matches on filenames only and
// never reads transcript content.
func findSessionFile(root, partialID string, idOf func(path string, d os.DirEntry) (string, bool)) (string, string, error) {
	var matches []sessionFile
	for _, f := range walkSessionFiles(root, "search", idOf) {
		if strings.HasPrefix(f.id, partialID) {
			matches = append(matches, f)
		}
	}
	m, err := uniqueMatch(partialID, matches)
	if err != nil {
		return "", "", err
	}
	return m.id, m.path, nil
}

// uniqueMatch returns the single element of matches, or the shared partial-ID
// error every provider's FindSessionByID reports: not found for none,
// ambiguous for more than one.
func uniqueMatch[T any](partialID string, matches []T) (T, error) {
	var zero T
	switch len(matches) {
	case 0:
		return zero, fmt.Errorf("session not found: %q", partialID)
	case 1:
		return matches[0], nil
	default:
		return zero, fmt.Errorf("ambiguous session ID %q matches %d sessions", partialID, len(matches))
	}
}

// reportSkippedPaths prints a user-friendly warning about paths that couldn't be accessed.
func reportSkippedPaths(skippedPaths []string, operation string) {
	if len(skippedPaths) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "\n⚠ Warning: Could not access %d path(s) during %s:\n", len(skippedPaths), operation)
	for _, p := range skippedPaths {
		fmt.Fprintf(os.Stderr, "  - %s\n", p)
	}
	fmt.Fprintf(os.Stderr, "Check permissions or see logs at ~/.confab/logs/confab.log\n\n")
}

// TruncateUTF8 returns s truncated so its byte length is at most maxBytes,
// without splitting a multi-byte rune. If truncation occurs and maxBytes >= 3,
// appends "..." (3 ASCII bytes) to indicate continuation. Returns s unchanged
// if len(s) <= maxBytes. Returns "" when maxBytes <= 0.
func TruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// If maxBytes is too small to hold any content plus "...", just
	// truncate to maxBytes without a suffix.
	if maxBytes < 3 {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	// Reserve space for the "..." suffix.
	cut := maxBytes - 3
	if cut <= 0 {
		return "..."
	}
	// Back up to a valid UTF-8 boundary.
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// SessionInfo is the cross-provider shape returned by Provider.ScanSessions
// and Provider.FindSessionByID. Concrete provider types may keep richer
// internal forms (e.g. CodexSessionInfo) and project to SessionInfo at
// the seams.
type SessionInfo struct {
	SessionID        string
	TranscriptPath   string
	ProjectPath      string
	ModTime          time.Time
	SizeBytes        int64
	Summary          string
	FirstUserMessage string
}

// hasDotDotComponent reports whether cleaned (a filepath.Clean'd path)
// contains a ".." path component.
func hasDotDotComponent(cleaned string) bool {
	for part := range strings.SplitSeq(cleaned, string(filepath.Separator)) {
		if part == ".." {
			return true
		}
	}
	return false
}

// pathIsUnderAnyRoot reports whether cleaned (an absolute, cleaned path)
// lies under any of the allowedRoots after resolving parent-directory
// symlinks. Falls back to lexical containment if symlink resolution fails.
func pathIsUnderAnyRoot(cleaned string, allowedRoots []string) bool {
	parentDir := filepath.Dir(cleaned)
	resolvedParent, parentErr := filepath.EvalSymlinks(parentDir)
	resolvedPath := ""
	if parentErr == nil {
		resolvedPath = filepath.Join(resolvedParent, filepath.Base(cleaned))
	}

	for _, root := range allowedRoots {
		cleanRoot := filepath.Clean(root)
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			resolvedRoot = cleanRoot
		}
		if parentErr == nil {
			if strings.HasPrefix(resolvedPath, resolvedRoot+string(filepath.Separator)) {
				return true
			}
		} else {
			// The file's parent may not exist yet when a fresh hook fires.
			// Fall back to lexical containment.
			if strings.HasPrefix(cleaned, cleanRoot+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

// SessionMetadata is the parsed metadata for a transcript file or in-memory
// chunk. SummaryLinks are Claude-only and stay nil for other providers.
type SessionMetadata struct {
	Summary          string
	FirstUserMessage string
	SummaryLinks     []SummaryLink
}
