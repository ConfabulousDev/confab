// ABOUTME: Tests for the confab session download command.
// ABOUTME: Validates path construction, stdout streaming, --output-dir, and error handling.
package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	confabhttp "github.com/ConfabulousDev/confab/pkg/http"
	"github.com/ConfabulousDev/confab/pkg/utils"
)

func TestBuildSessionFilesPath(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want string
	}{
		{"simple uuid", "abc-123", "/api/v1/sessions/abc-123/files"},
		{"special characters", "id/with spaces", "/api/v1/sessions/id%2Fwith%20spaces/files"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildSessionFilesPath(tt.id)
			if got != tt.want {
				t.Errorf("buildSessionFilesPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildSessionFileDownloadPath(t *testing.T) {
	tests := []struct {
		name     string
		id       string
		fileName string
		want     string
	}{
		{
			"transcript",
			"abc-123",
			"transcript.jsonl",
			"/api/v1/sessions/abc-123/files/download?file_name=transcript.jsonl",
		},
		{
			"agent file",
			"abc-123",
			"agent-xyz.jsonl",
			"/api/v1/sessions/abc-123/files/download?file_name=agent-xyz.jsonl",
		},
		{
			"special characters in id",
			"id/with spaces",
			"transcript.jsonl",
			"/api/v1/sessions/id%2Fwith%20spaces/files/download?file_name=transcript.jsonl",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildSessionFileDownloadPath(tt.id, tt.fileName)
			if got != tt.want {
				t.Errorf("buildSessionFileDownloadPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

// newTestServer creates a server that handles both file list and download endpoints.
func newTestServer(files []sessionFile, fileContents map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/api/v1/sessions/test-uuid/files" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(sessionFilesResponse{Files: files})
			return
		}
		if path == "/api/v1/sessions/test-uuid/files/download" {
			fileName := r.URL.Query().Get("file_name")
			content, ok := fileContents[fileName]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"error":"File not found"}`))
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write([]byte(content))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"Not found"}`))
	}))
}

func TestRunSessionDownload_DefaultMode(t *testing.T) {
	files := []sessionFile{
		{FileName: "transcript.jsonl", FileType: "transcript", LastSyncedLine: 100},
		{FileName: "agent-abc.jsonl", FileType: "agent", LastSyncedLine: 50},
	}
	fileContents := map[string]string{
		"transcript.jsonl": `{"type":"user","message":"hello"}` + "\n" + `{"type":"assistant","message":"hi"}` + "\n",
	}
	server := newTestServer(files, fileContents)
	defer server.Close()

	cfg := &config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}
	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Capture stdout by streaming to a buffer via GetRawToWriter
	var buf bytes.Buffer
	path := buildSessionFileDownloadPath("test-uuid", "transcript.jsonl")
	if err := client.GetRawToWriter(path, &buf); err != nil {
		t.Fatalf("GetRawToWriter() error = %v", err)
	}

	want := `{"type":"user","message":"hello"}` + "\n" + `{"type":"assistant","message":"hi"}` + "\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestRunSessionDownload_OutputDir(t *testing.T) {
	files := []sessionFile{
		{FileName: "transcript.jsonl", FileType: "transcript", LastSyncedLine: 100},
		{FileName: "agent-abc.jsonl", FileType: "agent", LastSyncedLine: 50},
	}
	fileContents := map[string]string{
		"transcript.jsonl": `{"type":"user","message":"hello"}` + "\n",
		"agent-abc.jsonl":  `{"type":"tool","name":"bash"}` + "\n",
	}
	server := newTestServer(files, fileContents)
	defer server.Close()

	cfg := &config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}
	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	outputDir := t.TempDir()
	if err := downloadAllFiles(client, "test-uuid", outputDir, files); err != nil {
		t.Fatalf("downloadAllFiles() error = %v", err)
	}

	// Verify both files were written
	for fileName, wantContent := range fileContents {
		gotBytes, err := os.ReadFile(filepath.Join(outputDir, fileName))
		if err != nil {
			t.Fatalf("failed to read %s: %v", fileName, err)
		}
		if string(gotBytes) != wantContent {
			t.Errorf("%s: got %q, want %q", fileName, string(gotBytes), wantContent)
		}
	}
}

func TestRunSessionDownload_NotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"Session not found"}`))
	}))
	defer server.Close()

	cfg := &config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}
	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	var filesResp sessionFilesResponse
	err = client.Get(buildSessionFilesPath("nonexistent"), &filesResp)
	if err == nil {
		t.Fatal("expected error for 404 response")
	}
}

func TestRunSessionDownload_EmptyFileList(t *testing.T) {
	server := newTestServer([]sessionFile{}, nil)
	defer server.Close()

	cfg := &config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}
	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	var filesResp sessionFilesResponse
	if err := client.Get(buildSessionFilesPath("test-uuid"), &filesResp); err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if len(filesResp.Files) != 0 {
		t.Errorf("expected empty files list, got %d files", len(filesResp.Files))
	}
}

func TestRunSessionDownload_NoTranscriptFile(t *testing.T) {
	// Only agent files, no transcript
	files := []sessionFile{
		{FileName: "agent-abc.jsonl", FileType: "agent", LastSyncedLine: 50},
	}
	server := newTestServer(files, nil)
	defer server.Close()

	cfg := &config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}
	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	err = downloadMainTranscript(client, "test-uuid", files)
	if err == nil {
		t.Fatal("expected error when no transcript file exists")
	}
	if err.Error() != "no transcript file found for session" {
		t.Errorf("unexpected error: %v", err)
	}
}

// TestDownloadAllFiles_RejectsUnsafeNames: backend file names are chosen by
// the uploader, and a session shared by another user can carry any name. A
// name that is absolute, escapes the output dir, or is not in clean form
// (so two names could alias one local path) must be rejected and reported,
// and nothing may be written outside the output dir.
func TestDownloadAllFiles_RejectsUnsafeNames(t *testing.T) {
	// Every file is served with marker content; we then assert no file
	// containing the marker exists outside outputDir.
	const marker = "TRAVERSAL_MARKER_CONTENT"

	maliciousNames := []string{
		"",
		"..",
		"../",
		"../passwd",
		"../../etc/passwd",
		"/etc/passwd",
		"a/../../passwd",
		"./x",
		"a//b",
		"a/../b",
		"a/",
	}
	files := make([]sessionFile, 0, len(maliciousNames))
	fileContents := make(map[string]string)
	for _, name := range maliciousNames {
		files = append(files, sessionFile{FileName: name, FileType: "agent"})
		fileContents[name] = marker
	}
	client := newDownloadTestClient(t, files, fileContents)

	outerDir := t.TempDir()
	outputDir := filepath.Join(outerDir, "session")

	// Plant a sentinel above outputDir so we can prove nothing
	// overwrote it.
	sentinelPath := filepath.Join(outerDir, "passwd")
	if err := os.WriteFile(sentinelPath, []byte("SENTINEL"), 0600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	err := downloadAllFiles(client, "test-uuid", outputDir, files)
	if err == nil {
		t.Fatal("unsafe file names must be rejected with an error, got nil")
	}
	for _, name := range maliciousNames {
		if !strings.Contains(err.Error(), strconv.Quote(name)) {
			t.Errorf("error must report rejected name %q; got %v", name, err)
		}
	}

	if data, err := os.ReadFile(sentinelPath); err != nil {
		t.Errorf("sentinel disappeared: %v", err)
	} else if string(data) != "SENTINEL" {
		t.Errorf("sentinel was overwritten: %q", data)
	}

	// Nothing with the marker may exist anywhere: rejected names are not
	// rewritten to a benign basename either.
	err = filepath.Walk(outerDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if strings.Contains(string(data), marker) {
			t.Errorf("rejected name was written to %q", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
}

// TestDownloadAllFiles_RefusesSymlinkEscape: a symlink already inside the
// output dir that points outside must not let a (lexically clean) name
// write through it.
func TestDownloadAllFiles_RefusesSymlinkEscape(t *testing.T) {
	files := []sessionFile{{FileName: "evil/passwd", FileType: "agent"}}
	client := newDownloadTestClient(t, files, map[string]string{"evil/passwd": "ESCAPED"})

	outerDir := t.TempDir()
	outputDir := filepath.Join(outerDir, "session")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(outerDir, filepath.Join(outputDir, "evil")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	err := downloadAllFiles(client, "test-uuid", outputDir, files)
	if err == nil || !strings.Contains(err.Error(), "evil/passwd") {
		t.Fatalf("a write through an escaping symlink must be refused and reported; got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(outerDir, "passwd")); !os.IsNotExist(statErr) {
		t.Errorf("file escaped the output dir through a symlink (stat err = %v)", statErr)
	}
}

// newDownloadTestClient starts a test server for files and returns a client
// pointed at it.
func newDownloadTestClient(t *testing.T, files []sessionFile, fileContents map[string]string) *confabhttp.Client {
	t.Helper()
	server := newTestServer(files, fileContents)
	t.Cleanup(server.Close)
	client, err := confabhttp.NewClient(&config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

// assertFileContent fails unless path holds exactly want.
func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("expected file %s: %v", path, err)
		return
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
}

// TestDownloadAllFiles_KeepsOpenCodeChildrenDistinct: an OpenCode root
// messages.jsonl and its children opencode/<id>/messages.jsonl must each
// land at their own path, not overwrite one another.
func TestDownloadAllFiles_KeepsOpenCodeChildrenDistinct(t *testing.T) {
	files := []sessionFile{
		{FileName: "messages.jsonl", FileType: "transcript"},
		{FileName: "opencode/c1/messages.jsonl", FileType: "agent"},
		{FileName: "opencode/c2/messages.jsonl", FileType: "agent"},
	}
	contents := map[string]string{
		"messages.jsonl":             "ROOT\n",
		"opencode/c1/messages.jsonl": "CHILD1\n",
		"opencode/c2/messages.jsonl": "CHILD2\n",
	}
	client := newDownloadTestClient(t, files, contents)
	outputDir := t.TempDir()

	stderr := captureStderr(t, func() {
		if err := downloadAllFiles(client, "test-uuid", outputDir, files); err != nil {
			t.Errorf("downloadAllFiles: %v", err)
		}
	})

	for name, want := range contents {
		assertFileContent(t, filepath.Join(outputDir, filepath.FromSlash(name)), want)
	}
	// Each written path is reported on stderr with its file type.
	for _, f := range files {
		want := filepath.Join(outputDir, filepath.FromSlash(f.FileName)) + " (" + f.FileType + ")"
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must report %q; got:\n%s", want, stderr)
		}
	}
	if !strings.Contains(stderr, "Downloaded 3 files to "+outputDir) {
		t.Errorf("stderr must keep the summary line; got:\n%s", stderr)
	}
}

// TestDownloadAllFiles_KeepsWorkflowJournalsDistinct: journals of two
// Claude workflow runs share a basename and must both be kept; Cursor
// subagents keep their subagents/ layout.
func TestDownloadAllFiles_KeepsWorkflowJournalsDistinct(t *testing.T) {
	files := []sessionFile{
		{FileName: "subagents/workflows/run1/journal.jsonl", FileType: "workflow_journal"},
		{FileName: "subagents/workflows/run2/journal.jsonl", FileType: "workflow_journal"},
		{FileName: "subagents/workflows/run1/agent-a.jsonl", FileType: "agent"},
		{FileName: "root.jsonl", FileType: "transcript"},
		{FileName: "subagents/sub1.jsonl", FileType: "agent"},
	}
	contents := map[string]string{
		"subagents/workflows/run1/journal.jsonl": "J1\n",
		"subagents/workflows/run2/journal.jsonl": "J2\n",
		"subagents/workflows/run1/agent-a.jsonl": "A\n",
		"root.jsonl":                             "ROOT\n",
		"subagents/sub1.jsonl":                   "SUB\n",
	}
	client := newDownloadTestClient(t, files, contents)
	outputDir := t.TempDir()

	captureStderr(t, func() {
		if err := downloadAllFiles(client, "test-uuid", outputDir, files); err != nil {
			t.Errorf("downloadAllFiles: %v", err)
		}
	})

	for name, want := range contents {
		assertFileContent(t, filepath.Join(outputDir, filepath.FromSlash(name)), want)
	}
}

// TestDownloadAllFiles_RemovesPartialFileOnFailure: a file whose download
// fails must not be left on disk, while the files that succeeded stay.
func TestDownloadAllFiles_RemovesPartialFileOnFailure(t *testing.T) {
	files := []sessionFile{
		{FileName: "transcript.jsonl", FileType: "transcript"},
		{FileName: "opencode/c1/messages.jsonl", FileType: "agent"},
	}
	// Serve the child with a body over the stream cap so the copy fails
	// after bytes have already been written.
	restore := confabhttp.SetMaxStreamSizeForTest(4)
	defer restore()
	contents := map[string]string{
		"transcript.jsonl":           "OK",
		"opencode/c1/messages.jsonl": "TOO-LONG-BODY",
	}
	client := newDownloadTestClient(t, files, contents)
	outputDir := t.TempDir()

	var err error
	captureStderr(t, func() { err = downloadAllFiles(client, "test-uuid", outputDir, files) })
	if err == nil || !strings.Contains(err.Error(), "opencode/c1/messages.jsonl") {
		t.Fatalf("expected the failed file to be reported; got %v", err)
	}
	failed := filepath.Join(outputDir, "opencode", "c1", "messages.jsonl")
	if _, statErr := os.Stat(failed); !os.IsNotExist(statErr) {
		t.Errorf("partial file %s must be removed (stat err = %v)", failed, statErr)
	}
	assertFileContent(t, filepath.Join(outputDir, "transcript.jsonl"), "OK")
}

func TestRunSessionDownload_PartialFailure(t *testing.T) {
	files := []sessionFile{
		{FileName: "transcript.jsonl", FileType: "transcript", LastSyncedLine: 100},
		{FileName: "agent-abc.jsonl", FileType: "agent", LastSyncedLine: 50},
	}
	// Only serve the transcript, agent download will 404
	fileContents := map[string]string{
		"transcript.jsonl": `{"type":"user","message":"hello"}` + "\n",
	}
	server := newTestServer(files, fileContents)
	defer server.Close()

	cfg := &config.UploadConfig{BackendURL: server.URL, APIKey: "test-key"}
	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	outputDir := t.TempDir()
	err = downloadAllFiles(client, "test-uuid", outputDir, files)
	if err == nil {
		t.Fatal("expected error for partial failure")
	}

	// Verify the successful file was kept
	gotBytes, readErr := os.ReadFile(filepath.Join(outputDir, "transcript.jsonl"))
	if readErr != nil {
		t.Fatalf("successful file should be kept: %v", readErr)
	}
	if string(gotBytes) != fileContents["transcript.jsonl"] {
		t.Errorf("transcript content mismatch: got %q", string(gotBytes))
	}
}
