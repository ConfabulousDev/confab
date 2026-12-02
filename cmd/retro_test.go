// ABOUTME: Tests for the confab retro command.
// ABOUTME: Validates that retro always writes files (fresh temp dir by default, or --output-dir), never stdout.
package cmd

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const retroTestTranscript = "<transcript>\n<user>Hello</user>\n</transcript>"

// retroTestBackend serves a condensed-transcript response and records the
// request URI it was asked for.
func retroTestBackend(t *testing.T, gotURI *string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotURI != nil {
			*gotURI = r.URL.RequestURI()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{
				"session_id":  "uuid-123",
				"external_id": "ext-456",
				"title":       "Test Session",
			},
			"transcript": retroTestTranscript,
		})
	}))
	t.Cleanup(server.Close)
	return server
}

// seedRetroConfig points the config at backendURL and isolates TMPDIR, so the
// default output dir lands in a fresh test-owned directory. It returns that
// TMPDIR.
func seedRetroConfig(t *testing.T, backendURL string) string {
	t.Helper()
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"backend_url":"`+backendURL+`","api_key":"test-key"}`), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("CONFAB_CONFIG_PATH", cfgPath)
	tempRoot := filepath.Join(tmpDir, "tmp")
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tempRoot)
	return tempRoot
}

// runRetroCapturing runs runRetro and returns its stdout and stderr.
func runRetroCapturing(t *testing.T, id, outputDir string) (stdout, stderr string, err error) {
	t.Helper()
	stderr = captureStderr(t, func() {
		stdout = captureStdout(t, func() { err = runRetro(id, outputDir) })
	})
	return stdout, stderr, err
}

// wrotePaths returns the paths reported by the "Wrote <path>" lines on stderr.
func wrotePaths(stderr string) []string {
	var paths []string
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if p, ok := strings.CutPrefix(line, "Wrote "); ok {
			paths = append(paths, p)
		}
	}
	return paths
}

// assertRetroFiles checks the two files in dir: response.json holds only the
// metadata, and transcript.xml holds the condensed transcript.
func assertRetroFiles(t *testing.T, dir string) {
	t.Helper()
	jsonContent, err := os.ReadFile(filepath.Join(dir, "response.json"))
	if err != nil {
		t.Fatalf("read response.json: %v", err)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(jsonContent, &parsed); err != nil {
		t.Fatalf("response.json is not valid JSON: %v", err)
	}
	if _, ok := parsed["transcript"]; ok {
		t.Errorf("response.json must not duplicate the transcript (it lives in transcript.xml):\n%s", jsonContent)
	}
	if len(parsed) != 1 {
		t.Errorf("response.json must hold only metadata, got keys %v", slices.Sorted(maps.Keys(parsed)))
	}
	var meta map[string]any
	if err := json.Unmarshal(parsed["metadata"], &meta); err != nil || meta["external_id"] != "ext-456" {
		t.Errorf("response.json metadata = %s, want the backend's metadata (external_id ext-456)", parsed["metadata"])
	}

	xmlContent, err := os.ReadFile(filepath.Join(dir, "transcript.xml"))
	if err != nil {
		t.Fatalf("read transcript.xml: %v", err)
	}
	if string(xmlContent) != retroTestTranscript {
		t.Errorf("transcript.xml = %q, want %q", xmlContent, retroTestTranscript)
	}
}

// TestRunRetro_DefaultWritesFreshTempDir (kata jvwq): without --output-dir,
// retro writes both files to a new confab-retro-* dir under os.TempDir(),
// reports their paths on stderr and prints nothing on stdout.
func TestRunRetro_DefaultWritesFreshTempDir(t *testing.T) {
	tempRoot := seedRetroConfig(t, retroTestBackend(t, nil).URL)

	stdout, stderr, err := runRetroCapturing(t, "uuid-123", "")
	if err != nil {
		t.Fatalf("runRetro() error = %v", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty: retro never writes data to stdout", stdout)
	}
	paths := wrotePaths(stderr)
	if len(paths) != 2 {
		t.Fatalf("stderr must report exactly two written paths, got %q", stderr)
	}
	dir := filepath.Dir(paths[0])
	if filepath.Dir(paths[1]) != dir {
		t.Errorf("both files must be written to one dir, got %q", paths)
	}
	if filepath.Dir(dir) != tempRoot || !strings.HasPrefix(filepath.Base(dir), "confab-retro-") {
		t.Errorf("default output dir = %q, want a confab-retro-* dir directly under %q", dir, tempRoot)
	}
	if filepath.Base(paths[0]) != "response.json" || filepath.Base(paths[1]) != "transcript.xml" {
		t.Errorf("written paths = %q, want response.json then transcript.xml", paths)
	}
	assertRetroFiles(t, dir)
}

// TestRunRetro_DefaultDirIsNewEachRun: repeated retros never overwrite each
// other's files.
func TestRunRetro_DefaultDirIsNewEachRun(t *testing.T) {
	seedRetroConfig(t, retroTestBackend(t, nil).URL)

	_, first, err := runRetroCapturing(t, "uuid-123", "")
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := runRetroCapturing(t, "uuid-123", "")
	if err != nil {
		t.Fatal(err)
	}
	if a, b := wrotePaths(first), wrotePaths(second); len(a) == 0 || len(b) == 0 || filepath.Dir(a[0]) == filepath.Dir(b[0]) {
		t.Errorf("two runs must use two dirs; got %q and %q", a, b)
	}
}

// TestRunRetro_OutputDirIsHonoured: --output-dir replaces the temp dir and is
// created (nested) if missing.
func TestRunRetro_OutputDirIsHonoured(t *testing.T) {
	tempRoot := seedRetroConfig(t, retroTestBackend(t, nil).URL)
	outputDir := filepath.Join(t.TempDir(), "nested", "deep", "retro-out")

	stdout, stderr, err := runRetroCapturing(t, "uuid-123", outputDir)
	if err != nil {
		t.Fatalf("runRetro() error = %v", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := []string{filepath.Join(outputDir, "response.json"), filepath.Join(outputDir, "transcript.xml")}
	if got := wrotePaths(stderr); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("stderr paths = %q, want %q", got, want)
	}
	assertRetroFiles(t, outputDir)
	if entries, _ := os.ReadDir(tempRoot); len(entries) != 0 {
		t.Errorf("--output-dir must not also create a temp dir; found %d entries in TMPDIR", len(entries))
	}
}

// TestRunRetro_RequestsFullCondensedTranscript: retro no longer truncates, so
// the request carries no max_chars, and the id is path-escaped.
func TestRunRetro_RequestsFullCondensedTranscript(t *testing.T) {
	var gotURI string
	seedRetroConfig(t, retroTestBackend(t, &gotURI).URL)

	if _, _, err := runRetroCapturing(t, "a/b c", ""); err != nil {
		t.Fatal(err)
	}
	if want := "/api/v1/sessions/a%2Fb%20c/condensed-transcript"; gotURI != want {
		t.Errorf("request URI = %q, want %q", gotURI, want)
	}
}

// TestRunRetro_FailedFetchCreatesNoDir: an unknown session must not leave an
// empty temp dir behind.
func TestRunRetro_FailedFetchCreatesNoDir(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Session not found"}`))
	}))
	defer server.Close()
	tempRoot := seedRetroConfig(t, server.URL)

	stdout, _, err := runRetroCapturing(t, "nope", "")
	if err == nil {
		t.Fatal("runRetro() on an unknown session: want error")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if entries, _ := os.ReadDir(tempRoot); len(entries) != 0 {
		t.Errorf("a failed fetch must not create an output dir; found %d entries in TMPDIR", len(entries))
	}
}

// TestRetroHasNoMaxCharsFlag (kata jvwq): --max-chars was removed; retro
// always fetches the whole condensed transcript.
func TestRetroHasNoMaxCharsFlag(t *testing.T) {
	if f := retroCmd.Flags().Lookup("max-chars"); f != nil {
		t.Errorf("retro must not have a --max-chars flag")
	}
	t.Setenv("HOME", t.TempDir())
	code, stderr := runCapturingStderr(t, []string{"retro", "--max-chars", "5", "uuid-123"})
	if code != 1 || !strings.Contains(stderr, "unknown flag: --max-chars") {
		t.Errorf("retro --max-chars: exit %d, stderr %q; want exit 1 with an unknown-flag error", code, stderr)
	}
}
