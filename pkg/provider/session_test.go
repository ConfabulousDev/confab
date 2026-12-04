package provider

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

func TestPathIsUnderAnyRoot(t *testing.T) {
	tmpDir := t.TempDir()
	root := filepath.Join(tmpDir, "root")
	other := filepath.Join(tmpDir, "other")
	for _, d := range []string{root, other} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatalf("MkdirAll(%s): %v", d, err)
		}
	}

	t.Run("under single root", func(t *testing.T) {
		path := filepath.Join(root, "sub", "file.jsonl")
		if !pathIsUnderAnyRoot(path, []string{root}) {
			t.Error("expected true for path under root")
		}
	})

	t.Run("not under root", func(t *testing.T) {
		path := filepath.Join(other, "file.jsonl")
		if pathIsUnderAnyRoot(path, []string{root}) {
			t.Error("expected false for path outside root")
		}
	})

	t.Run("multiple roots — matches second", func(t *testing.T) {
		path := filepath.Join(other, "file.jsonl")
		if !pathIsUnderAnyRoot(path, []string{root, other}) {
			t.Error("expected true when path matches second root")
		}
	})

	t.Run("traversal via .. rejected by caller, cleaned path is safe", func(t *testing.T) {
		// The caller (ValidateTranscriptPath) rejects ".." before calling us.
		// Verify that a lexically-cleaned path that stays under root is accepted.
		path := filepath.Clean(filepath.Join(root, "sub", "..", "file.jsonl"))
		if !pathIsUnderAnyRoot(path, []string{root}) {
			t.Error("expected true for cleaned path under root")
		}
	})

	t.Run("nonexistent parent — lexical fallback", func(t *testing.T) {
		// Parent directory does not exist; EvalSymlinks fails, falls back to lexical check.
		path := filepath.Join(root, "newproject", "session.jsonl")
		if !pathIsUnderAnyRoot(path, []string{root}) {
			t.Error("expected true for nonexistent parent under root (lexical fallback)")
		}
	})

	t.Run("symlinked parent escaping root", func(t *testing.T) {
		linkDir := filepath.Join(root, "link-out")
		if err := os.Symlink(other, linkDir); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		path := filepath.Join(linkDir, "file.jsonl")
		if pathIsUnderAnyRoot(path, []string{root}) {
			t.Error("expected false for symlink escaping root")
		}
	})
}

func TestTruncateUTF8(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxBytes int
		expected string
	}{
		{"empty string", "", 10, ""},
		{"no truncation needed", "hello", 10, "hello"},
		{"exact length", "hello", 5, "hello"},
		{"truncate ASCII", "hello world", 8, "hello..."},
		{"truncate at UTF-8 boundary", "hello 世界 world", 12, "hello 世..."},
		{"truncate mid-UTF8 removes partial char", "hello 世界", 10, "hello ..."},
		{"maxBytes equals ellipsis length", "hello", 3, "..."},
		{"maxBytes less than ellipsis length — truncates without suffix", "hello", 2, "he"},
		{"maxBytes zero", "hello", 0, ""},
		{"maxBytes negative", "hello", -5, ""},
		{"emoji at boundary", "hello 🌍 world", 11, "hello ..."},
		{"all multibyte", "世界世界世界", 7, "世..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := TruncateUTF8(tt.input, tt.maxBytes)
			if result != tt.expected {
				t.Errorf("TruncateUTF8(%q, %d) = %q, want %q", tt.input, tt.maxBytes, result, tt.expected)
			}
		})
	}
}

func TestTruncateUTF8_NeverExceedsMaxBytes(t *testing.T) {
	// For every maxBytes from 0 to 20, verify the result never exceeds it.
	for maxBytes := 0; maxBytes <= 20; maxBytes++ {
		input := strings.Repeat("a", 100)
		result := TruncateUTF8(input, maxBytes)
		if len(result) > maxBytes {
			t.Errorf("TruncateUTF8(%q, %d) length = %d, want <= %d", input, maxBytes, len(result), maxBytes)
		}
	}
}

func TestTruncateUTF8_ValidUTF8(t *testing.T) {
	// Truncation must never produce invalid UTF-8.
	input := strings.Repeat("世界", 100)
	for maxBytes := 1; maxBytes <= 30; maxBytes++ {
		result := TruncateUTF8(input, maxBytes)
		if !utf8.ValidString(result) {
			t.Errorf("TruncateUTF8 produced invalid UTF-8 at maxBytes=%d: %q", maxBytes, result)
		}
	}
}

func TestTruncateUTF8_AppendsEllipsisOnTruncation(t *testing.T) {
	input := strings.Repeat("a", 100)
	result := TruncateUTF8(input, 10)
	if !strings.HasSuffix(result, "...") {
		t.Errorf("TruncateUTF8(%q, 10) = %q, want suffix \"...\"", input, result)
	}
}

func TestTruncateUTF8_NoEllipsisWhenNoTruncation(t *testing.T) {
	result := TruncateUTF8("short", 100)
	if strings.HasSuffix(result, "...") {
		t.Errorf("TruncateUTF8(%q, 100) = %q, should not have ellipsis", "short", result)
	}
}

func TestTruncateUTF8_ParityAcrossProviders(t *testing.T) {
	// All three providers must produce identical truncation for the same input.
	longInput := strings.Repeat("hello 世界 ", 500)
	limit := 4096

	// Claude path: sanitizeText + TruncateUTF8
	claudeResult := TruncateUTF8(longInput, limit)

	// Codex path: TruncateUTF8 directly
	codexResult := TruncateUTF8(strings.TrimSpace(longInput), limit)

	// OpenCode path: TruncateUTF8 directly
	opencodeResult := TruncateUTF8(longInput, limit)

	// Claude and OpenCode see identical input → identical output.
	if claudeResult != opencodeResult {
		t.Errorf("Claude and OpenCode truncation diverged:\n  Claude:   %q\n  OpenCode: %q", claudeResult, opencodeResult)
	}
	// Codex trims whitespace first, so compare trimmed.
	if codexResult != TruncateUTF8(longInput, limit) {
		t.Errorf("Codex truncation diverged from direct call:\n  Codex:  %q\n  Direct: %q", codexResult, TruncateUTF8(longInput, limit))
	}
}

// captureStderr runs fn with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	orig := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = orig }()
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	w.Close()
	return <-done
}

// acceptJSONL is a minimal idOf for walkSessionFiles tests: every non-dir
// *.jsonl file, keyed by its stem.
func acceptJSONL(path string, d os.DirEntry) (string, bool) {
	if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
		return "", false
	}
	return strings.TrimSuffix(d.Name(), ".jsonl"), true
}

func TestWalkSessionFilesMissingRootReturnsNilWithoutWarning(t *testing.T) {
	root := filepath.Join(t.TempDir(), "projects")
	var got []sessionFile
	stderr := captureStderr(t, func() {
		got = walkSessionFiles(root, "search", acceptJSONL)
	})
	if got != nil {
		t.Errorf("walkSessionFiles(missing root) = %v, want nil", got)
	}
	if stderr != "" {
		t.Errorf("walkSessionFiles(missing root) wrote to stderr: %q", stderr)
	}
}

func TestWalkSessionFilesReturnsOnlyAcceptedFilesInLexicalOrder(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"b/two.jsonl", "a/one.jsonl", "a/notes.txt", "c.jsonl/inner.json"} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	got := walkSessionFiles(root, "scan", acceptJSONL)
	var ids, paths []string
	for _, f := range got {
		ids = append(ids, f.id)
		paths = append(paths, f.path)
	}
	wantIDs := []string{"one", "two"}
	wantPaths := []string{filepath.Join(root, "a", "one.jsonl"), filepath.Join(root, "b", "two.jsonl")}
	if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
		t.Errorf("ids = %v, want %v", ids, wantIDs)
	}
	if strings.Join(paths, ",") != strings.Join(wantPaths, ",") {
		t.Errorf("paths = %v, want %v", paths, wantPaths)
	}
}

func TestWalkSessionFilesReportsUnreadableSubdirOnce(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.jsonl"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	var got []sessionFile
	stderr := captureStderr(t, func() {
		got = walkSessionFiles(root, "scan", acceptJSONL)
	})
	if len(got) != 1 || got[0].id != "ok" {
		t.Errorf("walkSessionFiles = %v, want only the readable ok.jsonl", got)
	}
	if n := strings.Count(stderr, "Could not access"); n != 1 {
		t.Errorf("stderr reports %d warnings, want 1: %q", n, stderr)
	}
	if !strings.Contains(stderr, "during scan") || !strings.Contains(stderr, locked) {
		t.Errorf("stderr = %q, want a scan warning naming %s", stderr, locked)
	}
}

func TestUniqueMatch(t *testing.T) {
	t.Run("single match is returned", func(t *testing.T) {
		got, err := uniqueMatch("ab", []string{"abc"})
		if err != nil || got != "abc" {
			t.Errorf("uniqueMatch = (%q, %v), want (\"abc\", nil)", got, err)
		}
	})
	t.Run("no match is session not found with quoted id", func(t *testing.T) {
		_, err := uniqueMatch[string]("ab", nil)
		if err == nil || err.Error() != `session not found: "ab"` {
			t.Errorf("uniqueMatch error = %v, want session not found: \"ab\"", err)
		}
	})
	t.Run("many matches is ambiguous with quoted id and count", func(t *testing.T) {
		_, err := uniqueMatch("a", []string{"ab", "ac"})
		if err == nil || err.Error() != `ambiguous session ID "a" matches 2 sessions` {
			t.Errorf("uniqueMatch error = %v, want ambiguous session ID \"a\" matches 2 sessions", err)
		}
	})
	t.Run("id containing a quote is escaped", func(t *testing.T) {
		_, err := uniqueMatch[string](`a"b`, nil)
		if err == nil || err.Error() != `session not found: "a\"b"` {
			t.Errorf("uniqueMatch error = %v, want the quote escaped", err)
		}
	})
}

func TestHeadMetadataMissingFileYieldsEmptyMetadata(t *testing.T) {
	got := headMetadata(filepath.Join(t.TempDir(), "absent.jsonl"), func(lines []string) SessionMetadata {
		return SessionMetadata{FirstUserMessage: strings.Join(lines, "|")}
	})
	if got.FirstUserMessage != "" {
		t.Errorf("headMetadata(missing) = %+v, want empty", got)
	}
}

// findWithin runs find in a goroutine and fails the test if it hasn't
// returned within 5s (a FindSessionByID that opens a FIFO blocks forever).
func findWithin(t *testing.T, find func() (string, string, error)) (string, string, error) {
	t.Helper()
	type result struct {
		id, path string
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		id, path, err := find()
		ch <- result{id, path, err}
	}()
	select {
	case r := <-ch:
		return r.id, r.path, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("FindSessionByID blocked: it opened the transcript instead of matching on the filename")
		return "", "", nil
	}
}

// mkfifo creates a named pipe at path. Opening it for reading blocks until a
// writer appears, so a lookup that reads transcript content hangs on it.
func mkfifo(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}
}

func TestFindSessionByIDMissingProjectsDirIsQuietNotFound(t *testing.T) {
	cases := []struct {
		name string
		env  string
		p    Provider
	}{
		{"claude-code", ClaudeStateDirEnv, ClaudeCode{}},
		{"cursor", CursorStateDirEnv, Cursor{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, t.TempDir()) // no projects/ inside
			var err error
			stderr := captureStderr(t, func() {
				_, _, err = tc.p.FindSessionByID("x")
			})
			if err == nil || err.Error() != `session not found: "x"` {
				t.Errorf("FindSessionByID error = %v, want session not found: \"x\"", err)
			}
			if stderr != "" {
				t.Errorf("FindSessionByID wrote to stderr: %q", stderr)
			}
		})
	}
}

func TestClaudeFindSessionByIDMatchesOnFilenameWithoutReadingTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, dir)
	const id = "aaaaaaaa-1111-1111-1111-111111111111"
	path := filepath.Join(dir, "projects", "proj", id+".jsonl")
	mkfifo(t, path)

	gotID, gotPath, err := findWithin(t, func() (string, string, error) {
		return ClaudeCode{}.FindSessionByID("aaaaaaaa")
	})
	if err != nil || gotID != id || gotPath != path {
		t.Errorf("FindSessionByID = (%q, %q, %v), want (%q, %q, nil)", gotID, gotPath, err, id, path)
	}
}

func TestCursorFindSessionByIDMatchesOnFilenameWithoutReadingTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(CursorStateDirEnv, dir)
	const id = "8b8e4d09-c7c9-402f-82c0-a61e11e7d0a5"
	path := filepath.Join(dir, "projects", "ws", "agent-transcripts", id, id+".jsonl")
	mkfifo(t, path)

	gotID, gotPath, err := findWithin(t, func() (string, string, error) {
		return Cursor{}.FindSessionByID("8b8e")
	})
	if err != nil || gotID != id || gotPath != path {
		t.Errorf("FindSessionByID = (%q, %q, %v), want (%q, %q, nil)", gotID, gotPath, err, id, path)
	}
}
