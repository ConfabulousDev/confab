// ABOUTME: Tests for the confab retro command.
// ABOUTME: Validates stdout-only output, --output-dir file writing (quiet stdout), and directory creation.
package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRetro_StdoutOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"metadata":   map[string]interface{}{"session_id": "uuid-123"},
			"transcript": "<transcript/>",
		})
	}))
	defer server.Close()

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	cfgContent := `{"backend_url":"` + server.URL + `","api_key":"test-key"}`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0600); err != nil {
		t.Fatalf("Failed to write config: %v", err)
	}
	t.Setenv("CONFAB_CONFIG_PATH", cfgPath)

	// Empty outputDir means stdout only — the JSON response is printed.
	var runErr error
	out := captureStdout(t, func() { runErr = runRetro("uuid-123", 0, "") })
	if runErr != nil {
		t.Fatalf("runRetro() error = %v", runErr)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("stdout is not the JSON response: %v (stdout=%q)", err, out)
	}
	if _, ok := parsed["transcript"]; !ok {
		t.Error("stdout JSON missing 'transcript' field")
	}
}

func TestRunRetro_OutputDir(t *testing.T) {
	transcriptXML := "<transcript>\n<user>Hello</user>\n</transcript>"
	backendResp := map[string]interface{}{
		"metadata": map[string]interface{}{
			"session_id":  "uuid-123",
			"external_id": "ext-456",
			"title":       "Test Session",
		},
		"transcript": transcriptXML,
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(backendResp)
	}))
	defer server.Close()

	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "retro-out")

	// Write a config file so EnsureAuthenticated succeeds
	cfgPath := filepath.Join(tmpDir, "config.json")
	cfgContent := `{"backend_url":"` + server.URL + `","api_key":"test-key"}`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0600); err != nil {
		t.Fatalf("Failed to write config: %v", err)
	}
	t.Setenv("CONFAB_CONFIG_PATH", cfgPath)

	// With --output-dir the response goes to files only: stdout stays empty so
	// the /retro skill's Bash call doesn't dump the whole transcript into the
	// agent's context. The written paths are reported on stderr instead.
	var runErr error
	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() { runErr = runRetro("uuid-123", 0, outputDir) })
	})
	if runErr != nil {
		t.Fatalf("runRetro() error = %v", runErr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty when --output-dir is set", stdout)
	}
	for _, name := range []string{"response.json", "transcript.xml"} {
		if !strings.Contains(stderr, filepath.Join(outputDir, name)) {
			t.Errorf("stderr %q does not report written path %s", stderr, name)
		}
	}

	// Check response.json was written
	jsonPath := filepath.Join(outputDir, "response.json")
	jsonContent, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("Failed to read response.json: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(jsonContent, &parsed); err != nil {
		t.Fatalf("response.json is not valid JSON: %v", err)
	}
	if _, ok := parsed["metadata"]; !ok {
		t.Error("response.json missing 'metadata' field")
	}

	// Check transcript.xml was written
	xmlPath := filepath.Join(outputDir, "transcript.xml")
	xmlContent, err := os.ReadFile(xmlPath)
	if err != nil {
		t.Fatalf("Failed to read transcript.xml: %v", err)
	}

	if string(xmlContent) != transcriptXML {
		t.Errorf("transcript.xml = %q, want %q", string(xmlContent), transcriptXML)
	}
}

func TestRunRetro_OutputDir_CreatesDirectory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"metadata":   map[string]interface{}{"session_id": "id"},
			"transcript": "<t/>",
		})
	}))
	defer server.Close()

	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "nested", "deep", "retro-out")

	cfgPath := filepath.Join(tmpDir, "config.json")
	cfgContent := `{"backend_url":"` + server.URL + `","api_key":"test-key"}`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0600); err != nil {
		t.Fatalf("Failed to write config: %v", err)
	}
	t.Setenv("CONFAB_CONFIG_PATH", cfgPath)

	err := runRetro("id", 0, outputDir)
	if err != nil {
		t.Fatalf("runRetro() error = %v", err)
	}

	// Both files should exist in the nested directory
	if _, err := os.Stat(filepath.Join(outputDir, "response.json")); err != nil {
		t.Errorf("response.json not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "transcript.xml")); err != nil {
		t.Errorf("transcript.xml not created: %v", err)
	}
}
