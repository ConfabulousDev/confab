package daemon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/provider"
)

func TestNewStateForProvider(t *testing.T) {
	state := NewStateForProvider("claude-code", "ext-123", "/path/to/transcript.jsonl", "/work/dir", 0)

	if state.ExternalID != "ext-123" {
		t.Errorf("expected ExternalID 'ext-123', got %q", state.ExternalID)
	}
	if state.TranscriptPath != "/path/to/transcript.jsonl" {
		t.Errorf("expected TranscriptPath '/path/to/transcript.jsonl', got %q", state.TranscriptPath)
	}
	if state.CWD != "/work/dir" {
		t.Errorf("expected CWD '/work/dir', got %q", state.CWD)
	}
	if state.PID != os.Getpid() {
		t.Errorf("expected PID %d, got %d", os.Getpid(), state.PID)
	}
	if state.ParentPID != 0 {
		t.Errorf("expected ParentPID 0, got %d", state.ParentPID)
	}
	if time.Since(state.StartedAt) > time.Second {
		t.Error("expected StartedAt to be recent")
	}
}

// TestState_LegacyServerURLFieldIgnored asserts a state file written by
// a previous CLI version (which carried a "server_url" field) loads
// cleanly into the slimmer struct. encoding/json drops the unknown key;
// re-Save() will write the file without it, completing self-heal.
func TestState_LegacyServerURLFieldIgnored(t *testing.T) {
	tmpDir := t.TempDir()
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	stateDir := filepath.Join(tmpDir, ".confab", "sync", "opencode")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	legacyJSON := `{"provider":"opencode","external_id":"legacy-url","transcript_path":"","server_url":"http://localhost:4096","cwd":"/work","pid":1,"inbox_path":"","started_at":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(stateDir, "legacy-url.json"), []byte(legacyJSON), 0600); err != nil {
		t.Fatalf("write legacy state: %v", err)
	}

	loaded, err := LoadStateForProvider("opencode", "legacy-url")
	if err != nil {
		t.Fatalf("load legacy state: %v", err)
	}
	if loaded == nil {
		t.Fatal("loaded state is nil")
	}
	if loaded.ExternalID != "legacy-url" {
		t.Errorf("ExternalID = %q", loaded.ExternalID)
	}
	if loaded.Provider != "opencode" {
		t.Errorf("Provider = %q", loaded.Provider)
	}
}

func TestNewStateForProvider_WithParentPID(t *testing.T) {
	state := NewStateForProvider("claude-code", "ext-456", "/path/to/transcript.jsonl", "/work/dir", 12345)

	if state.ParentPID != 12345 {
		t.Errorf("expected ParentPID 12345, got %d", state.ParentPID)
	}
}

func TestState_SaveAndLoad(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// Create and save state
	state := NewStateForProvider("claude-code", "test-external-id", "/path/to/transcript.jsonl", "/work/dir", 0)

	if err := state.Save(); err != nil {
		t.Fatalf("failed to save state: %v", err)
	}

	// Verify file was created
	statePath := filepath.Join(tmpDir, ".confab", "sync", "claude-code", "test-external-id.json")
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file not created: %v", err)
	}

	// Load state
	loaded, err := LoadStateForProvider("claude-code", "test-external-id")
	if err != nil {
		t.Fatalf("failed to load state: %v", err)
	}
	if loaded == nil {
		t.Fatal("loaded state is nil")
	}

	// Verify loaded state
	if loaded.ExternalID != "test-external-id" {
		t.Errorf("expected ExternalID 'test-external-id', got %q", loaded.ExternalID)
	}
	if loaded.TranscriptPath != "/path/to/transcript.jsonl" {
		t.Errorf("expected TranscriptPath '/path/to/transcript.jsonl', got %q", loaded.TranscriptPath)
	}
}

// TestState_SaveAndLoadForEveryProvider round-trips a state file under each
// provider's namespace: ~/.confab/sync/<provider>/<id>.json.
func TestState_SaveAndLoadForEveryProvider(t *testing.T) {
	for _, name := range []string{"claude-code", "codex", "opencode", "cursor"} {
		t.Run(name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)

			state := NewStateForProvider(name, "test-external-id", "/path/to/transcript.jsonl", "/work/dir", 0)
			if err := state.Save(); err != nil {
				t.Fatalf("failed to save state: %v", err)
			}

			statePath := filepath.Join(tmpDir, ".confab", "sync", name, "test-external-id.json")
			if _, err := os.Stat(statePath); err != nil {
				t.Fatalf("state file not created at the namespaced path: %v", err)
			}

			loaded, err := LoadStateForProvider(name, "test-external-id")
			if err != nil {
				t.Fatalf("failed to load state: %v", err)
			}
			if loaded == nil {
				t.Fatal("loaded state is nil")
			}
			if loaded.Provider != name {
				t.Fatalf("Provider = %q, want %q", loaded.Provider, name)
			}
		})
	}
}

func TestState_LoadNonExistent(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// Load non-existent state
	state, err := LoadStateForProvider("claude-code", "non-existent-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state != nil {
		t.Error("expected nil state for non-existent file")
	}
}

func TestState_Delete(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// Create and save state
	state := NewStateForProvider("claude-code", "delete-test-id", "/path", "/cwd", 0)
	if err := state.Save(); err != nil {
		t.Fatalf("failed to save state: %v", err)
	}

	// Verify file exists
	statePath := filepath.Join(tmpDir, ".confab", "sync", "claude-code", "delete-test-id.json")
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file not created: %v", err)
	}

	// Delete state
	if err := state.Delete(); err != nil {
		t.Fatalf("failed to delete state: %v", err)
	}

	// Verify file is gone
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Error("expected state file to be deleted")
	}
}

func TestState_IsDaemonRunning(t *testing.T) {
	state := NewStateForProvider("claude-code", "ext-id", "/path", "/cwd", 0)

	// Current process should be running
	if !state.IsDaemonRunning() {
		t.Error("expected daemon to be running (current process)")
	}

	// Non-existent PID should not be running
	state.PID = 999999999 // Very unlikely to exist
	if state.IsDaemonRunning() {
		t.Error("expected daemon to not be running (non-existent PID)")
	}

	// Invalid PID should not be running
	state.PID = 0
	if state.IsDaemonRunning() {
		t.Error("expected daemon to not be running (zero PID)")
	}

	state.PID = -1
	if state.IsDaemonRunning() {
		t.Error("expected daemon to not be running (negative PID)")
	}
}

// TestIsProcessRunning_WithRealSubprocess covers the deterministic
// positive-and-negative path of state.go:isProcessRunning by spawning
// a real subprocess. The existing TestState_IsDaemonRunning only used
// "PID=999999999, unlikely to exist" — true on developer machines but
// not guaranteed on busy CI workers, and the function's signal-0
// behavior was never verified against an actually-alive non-self PID.
func TestIsProcessRunning_WithRealSubprocess(t *testing.T) {
	cmd := exec.Command("sleep", "10")
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn subprocess: %v", err)
	}
	pid := cmd.Process.Pid

	if !isProcessRunning(pid) {
		t.Errorf("isProcessRunning(%d) = false while subprocess is alive; want true", pid)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill subprocess: %v", err)
	}
	// Drain the zombie so the kernel reaps the PID before we test
	// liveness. Otherwise signal-0 still reports "running" against the
	// zombie process.
	_, _ = cmd.Process.Wait()

	if isProcessRunning(pid) {
		t.Errorf("isProcessRunning(%d) = true after subprocess killed+reaped; want false", pid)
	}
}

func TestListAllStates(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// Create a few states
	state1 := NewStateForProvider("claude-code", "list-test-1", "/path1", "/cwd1", 0)
	state1.Save()

	state2 := NewStateForProvider("codex", "list-test-2", "/path2", "/cwd2", 0)
	state2.Save()

	state3 := NewStateForProvider("opencode", "list-test-3", "/path3", "/cwd3", 0)
	state3.Save()

	// List all states
	states, err := ListAllStates()
	if err != nil {
		t.Fatalf("failed to list states: %v", err)
	}

	if len(states) != 3 {
		t.Errorf("expected 3 states, got %d", len(states))
	}

	// Verify all states are present
	found := make(map[string]bool)
	for _, s := range states {
		found[s.ExternalID] = true
	}

	for _, id := range []string{"list-test-1", "list-test-2", "list-test-3"} {
		if !found[id] {
			t.Errorf("expected to find state with ID %q", id)
		}
	}
}

func TestListAllStates_EmptyDir(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// List states when sync dir doesn't exist
	states, err := ListAllStates()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(states) != 0 {
		t.Errorf("expected empty states list, got %d", len(states))
	}
}

func TestGetInboxPathForProvider(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	path, err := GetInboxPathForProvider("claude-code", "test-session-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := filepath.Join(tmpDir, ".confab", "sync", "claude-code", "test-session-id.inbox.jsonl")
	if path != expected {
		t.Errorf("expected path %q, got %q", expected, path)
	}
}

func TestNewStateForProvider_InboxPath(t *testing.T) {
	// Create temp directory for test
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	state := NewStateForProvider("claude-code", "inbox-test-id", "/path", "/cwd", 0)

	expected := filepath.Join(tmpDir, ".confab", "sync", "claude-code", "inbox-test-id.inbox.jsonl")
	if state.InboxPath != expected {
		t.Errorf("expected InboxPath %q, got %q", expected, state.InboxPath)
	}
}

// TestStatePathsRejectEmptyProvider asserts the empty provider no longer maps
// to the legacy flat ~/.confab/sync/<id>.json path: every path builder, Save
// and Load fail with provider.ErrNoProvider (kata szqt D2).
func TestStatePathsRejectEmptyProvider(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	if _, err := GetStatePathForProvider("", "x"); !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("GetStatePathForProvider(\"\") error = %v, want ErrNoProvider", err)
	}
	if _, err := GetInboxPathForProvider("", "x"); !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("GetInboxPathForProvider(\"\") error = %v, want ErrNoProvider", err)
	}
	if _, err := LoadStateForProvider("", "x"); !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("LoadStateForProvider(\"\") error = %v, want ErrNoProvider", err)
	}

	state := NewStateForProvider("", "x", "/path", "/cwd", 0)
	if err := state.Save(); !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("Save with empty provider: error = %v, want ErrNoProvider", err)
	}
	if _, err := os.Stat(filepath.Join(tmpDir, ".confab", "sync", "x.json")); !os.IsNotExist(err) {
		t.Errorf("Save with empty provider wrote a flat state file (stat err = %v)", err)
	}
}

// writeLegacyFlatState writes a pre-v0.16 flat state file
// (~/.confab/sync/<id>.json, no provider field) owned by a live PID.
func writeLegacyFlatState(t *testing.T, home, externalID string) string {
	t.Helper()
	syncDir := filepath.Join(home, ".confab", "sync")
	if err := os.MkdirAll(syncDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(syncDir, externalID+".json")
	body := fmt.Sprintf(`{"external_id":%q,"transcript_path":"/t.jsonl","cwd":"/cwd","pid":%d,"inbox_path":"","started_at":"2026-01-01T00:00:00Z"}`,
		externalID, os.Getpid())
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write flat state: %v", err)
	}
	return path
}

// TestLoadStateForProviderIgnoresLegacyFlatFile asserts claude-code no longer
// falls back to the legacy flat path, even when that file's PID is alive
// (kata szqt D1).
func TestLoadStateForProviderIgnoresLegacyFlatFile(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	writeLegacyFlatState(t, tmpDir, "flat-id")

	loaded, err := LoadStateForProvider("claude-code", "flat-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loaded != nil {
		t.Fatalf("LoadStateForProvider found the legacy flat state %+v, want nil", loaded)
	}
}

// TestListAllStatesIgnoresLegacyFlatFiles asserts a flat file directly under
// ~/.confab/sync is not listed (kata szqt D1): only provider subdirs count.
func TestListAllStatesIgnoresLegacyFlatFiles(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	writeLegacyFlatState(t, tmpDir, "flat-id")

	namespaced := NewStateForProvider("claude-code", "namespaced-id", "/t.jsonl", "/cwd", 0)
	if err := namespaced.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	states, err := ListAllStates()
	if err != nil {
		t.Fatalf("ListAllStates: %v", err)
	}
	if len(states) != 1 || states[0].ExternalID != "namespaced-id" {
		ids := make([]string, len(states))
		for i, s := range states {
			ids[i] = s.ExternalID
		}
		t.Fatalf("ListAllStates = %v, want only [namespaced-id]", ids)
	}
}
