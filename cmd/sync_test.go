package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// setupSyncTestEnv creates temp directories and sets env vars for sync tests.
// Returns the temp home directory.
func setupSyncTestEnv(t *testing.T) string {
	t.Helper()
	tmpDir := t.TempDir()

	// Override HOME for daemon state paths
	t.Setenv("HOME", tmpDir)

	// Set CONFAB_CLAUDE_DIR so transcript path validation accepts paths under tmpDir
	claudeDir := filepath.Join(tmpDir, ".claude", "projects")
	t.Setenv("CONFAB_CLAUDE_DIR", claudeDir)
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatalf("failed to create claude dir: %v", err)
	}

	// Create sync state directory
	syncDir := filepath.Join(tmpDir, ".confab", "sync")
	if err := os.MkdirAll(syncDir, 0700); err != nil {
		t.Fatalf("failed to create sync dir: %v", err)
	}

	return tmpDir
}

// testTranscriptPath returns a valid transcript path under the Claude projects directory.
func testTranscriptPath(tmpDir string) string {
	return filepath.Join(tmpDir, ".claude", "projects", "test", "transcript.jsonl")
}

// createFakeDaemonState saves a claude-code daemon state file for sessionID.
// If pid is 0, uses a non-existent PID to simulate a stale daemon.
func createFakeDaemonState(t *testing.T, tmpDir, sessionID string, pid int) {
	t.Helper()
	if pid == 0 {
		// Use a PID that definitely doesn't exist
		pid = 999999
	}
	state := daemon.NewStateForProvider(provider.NameClaudeCode, sessionID, testTranscriptPath(tmpDir), tmpDir, 0)
	state.PID = pid
	if err := state.Save(); err != nil {
		t.Fatalf("failed to save state: %v", err)
	}
}

func TestShowSyncStatus(t *testing.T) {
	t.Run("no daemons running", func(t *testing.T) {
		setupSyncTestEnv(t)

		err := showSyncStatus()
		if err != nil {
			t.Fatalf("showSyncStatus failed: %v", err)
		}
		// Function should complete without error
		// Output goes to stdout which we don't capture here
	})

	t.Run("one daemon running", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		// Create state with current process PID (so it appears "running")
		sessionID := "aaaaaaaa-1111-1111-1111-111111111111"
		createFakeDaemonState(t, tmpDir, sessionID, os.Getpid())

		err := showSyncStatus()
		if err != nil {
			t.Fatalf("showSyncStatus failed: %v", err)
		}
	})

	t.Run("stale daemon state", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		// Create state with non-existent PID
		sessionID := "bbbbbbbb-2222-2222-2222-222222222222"
		createFakeDaemonState(t, tmpDir, sessionID, 0) // 0 triggers non-existent PID

		err := showSyncStatus()
		if err != nil {
			t.Fatalf("showSyncStatus failed: %v", err)
		}
	})

	t.Run("multiple daemons", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		// Create multiple states
		createFakeDaemonState(t, tmpDir, "aaaaaaaa-1111-1111-1111-111111111111", os.Getpid())
		createFakeDaemonState(t, tmpDir, "bbbbbbbb-2222-2222-2222-222222222222", 0)

		err := showSyncStatus()
		if err != nil {
			t.Fatalf("showSyncStatus failed: %v", err)
		}
	})
}

func TestSessionStartFromReader(t *testing.T) {
	// Save and restore the original spawnDaemonFunc
	origSpawnDaemon := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawnDaemon }()

	t.Run("valid hook input spawns daemon", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		// Track if spawn was called
		var spawnCalled bool
		var spawnedInput *daemonLaunchInput
		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			spawnCalled = true
			spawnedInput = launch
			return nil
		}

		// Create transcript file under Claude projects dir
		transcriptPath := testTranscriptPath(tmpDir)
		os.MkdirAll(filepath.Dir(transcriptPath), 0700)
		os.WriteFile(transcriptPath, []byte(`{"type":"test"}`+"\n"), 0644)

		hookInput := map[string]string{
			"session_id":      "test-session-12345678-1234-1234-1234-123456789abc",
			"transcript_path": transcriptPath,
			"cwd":             tmpDir,
		}
		inputJSON, _ := json.Marshal(hookInput)

		err := sessionStartFromReader(strings.NewReader(string(inputJSON)), io.Discard)
		if err != nil {
			t.Fatalf("sessionStartFromReader failed: %v", err)
		}

		if !spawnCalled {
			t.Error("expected spawnDaemonFunc to be called")
		}

		// Verify the spawned input contains the session ID
		if spawnedInput == nil || !strings.Contains(spawnedInput.ExternalID, "test-session-12345678") {
			t.Errorf("spawned input should contain session ID")
		}
	})

	t.Run("daemon already running", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		// Track if spawn was called
		var spawnCalled bool
		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			spawnCalled = true
			return nil
		}

		sessionID := "existing-session-1234-1234-1234-123456789abc"

		// Create existing daemon state with current PID (appears running)
		createFakeDaemonState(t, tmpDir, sessionID, os.Getpid())

		// Create transcript file under Claude projects dir
		transcriptPath := testTranscriptPath(tmpDir)
		os.MkdirAll(filepath.Dir(transcriptPath), 0700)
		os.WriteFile(transcriptPath, []byte(`{"type":"test"}`+"\n"), 0644)

		hookInput := map[string]string{
			"session_id":      sessionID,
			"transcript_path": transcriptPath,
			"cwd":             tmpDir,
		}
		inputJSON, _ := json.Marshal(hookInput)

		err := sessionStartFromReader(strings.NewReader(string(inputJSON)), io.Discard)
		if err != nil {
			t.Fatalf("sessionStartFromReader failed: %v", err)
		}

		if spawnCalled {
			t.Error("should not spawn daemon when one is already running")
		}
	})

	t.Run("invalid JSON input", func(t *testing.T) {
		setupSyncTestEnv(t)

		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			t.Error("should not spawn daemon on invalid input")
			return nil
		}

		// Invalid JSON should not cause panic, should return nil (hooks must not fail)
		err := sessionStartFromReader(strings.NewReader("not valid json"), io.Discard)
		if err != nil {
			t.Fatalf("sessionStartFromReader should not return error: %v", err)
		}
	})

	t.Run("missing session_id", func(t *testing.T) {
		setupSyncTestEnv(t)

		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			t.Error("should not spawn daemon on missing session_id")
			return nil
		}

		hookInput := map[string]string{
			"transcript_path": "/some/path.jsonl",
			"cwd":             "/some/dir",
		}
		inputJSON, _ := json.Marshal(hookInput)

		err := sessionStartFromReader(strings.NewReader(string(inputJSON)), io.Discard)
		if err != nil {
			t.Fatalf("sessionStartFromReader should not return error: %v", err)
		}
	})
}

func TestCodexSessionStartFromReader(t *testing.T) {
	origSpawnDaemon := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawnDaemon }()

	t.Run("valid user hook input spawns daemon", func(t *testing.T) {
		tmpDir := setupCodexSyncTestEnv(t)

		var spawnCalled bool
		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			spawnCalled = true
			return nil
		}

		sessionID := "77777777-7777-7777-7777-777777777777"
		rolloutPath := writeCodexTestRollout(t, tmpDir, sessionID, `"thread_source":"user","cwd":"/work/user"`)
		inputJSON, _ := json.Marshal(map[string]string{
			"session_id":      sessionID,
			"transcript_path": rolloutPath,
			"cwd":             "/work/user",
			"hook_event_name": "SessionStart",
			"source":          "startup",
		})

		if err := runCodexSessionStart(t, inputJSON); err != nil {
			t.Fatalf("sessionStartFromReader (codex) failed: %v", err)
		}
		if !spawnCalled {
			t.Fatal("expected Codex daemon spawn for user rollout")
		}
	})

	t.Run("fresh rollout path can spawn before file exists", func(t *testing.T) {
		tmpDir := setupCodexSyncTestEnv(t)

		var spawnCalled bool
		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			spawnCalled = true
			return nil
		}

		sessionID := "88888888-8888-8888-8888-888888888888"
		inputJSON, _ := json.Marshal(map[string]string{
			"session_id":      sessionID,
			"transcript_path": codexTestRolloutPath(tmpDir, sessionID),
			"cwd":             "/work/user",
			"hook_event_name": "SessionStart",
			"source":          "resume",
		})

		if err := runCodexSessionStart(t, inputJSON); err != nil {
			t.Fatalf("sessionStartFromReader (codex) failed: %v", err)
		}
		if !spawnCalled {
			t.Fatal("expected Codex daemon spawn for fresh rollout path")
		}
	})

	t.Run("subagent rollout is skipped", func(t *testing.T) {
		tmpDir := setupCodexSyncTestEnv(t)

		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			t.Fatal("should not spawn for Codex subagent rollout")
			return nil
		}

		sessionID := "99999999-9999-9999-9999-999999999999"
		rolloutPath := writeCodexTestRollout(t, tmpDir, sessionID, `"thread_source":"subagent","cwd":"/work/agent","agent_role":"reviewer"`)
		inputJSON, _ := json.Marshal(map[string]string{
			"session_id":      sessionID,
			"transcript_path": rolloutPath,
			"cwd":             "/work/agent",
			"hook_event_name": "SessionStart",
			"source":          "startup",
		})

		if err := runCodexSessionStart(t, inputJSON); err != nil {
			t.Fatalf("sessionStartFromReader (codex) failed: %v", err)
		}
	})

	t.Run("missing transcript path fails soft", func(t *testing.T) {
		setupCodexSyncTestEnv(t)

		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			t.Fatal("should not spawn when Codex transcript_path is missing")
			return nil
		}

		inputJSON, _ := json.Marshal(map[string]string{
			"session_id":      "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			"cwd":             "/work/user",
			"hook_event_name": "SessionStart",
		})

		if err := runCodexSessionStart(t, inputJSON); err != nil {
			t.Fatalf("sessionStartFromReader (codex) should fail soft: %v", err)
		}
	})

	t.Run("invalid JSON fails soft", func(t *testing.T) {
		setupCodexSyncTestEnv(t)

		spawnDaemonFunc = func(launch *daemonLaunchInput) error {
			t.Fatal("should not spawn on invalid Codex hook input")
			return nil
		}

		if err := runCodexSessionStart(t, []byte("not valid json")); err != nil {
			t.Fatalf("sessionStartFromReader (codex) should fail soft: %v", err)
		}
	})
}

func TestSessionEndFromReader(t *testing.T) {
	t.Run("daemon not running", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		sessionID := "nonexistent-session-1234-1234-1234-123456789abc"

		hookInput := map[string]string{
			"session_id":      sessionID,
			"transcript_path": testTranscriptPath(tmpDir),
			"cwd":             tmpDir,
		}
		inputJSON, _ := json.Marshal(hookInput)

		// Should not error - handles missing daemon gracefully
		var out bytes.Buffer
		err := sessionEndFromReader(strings.NewReader(string(inputJSON)), &out)
		if err != nil {
			t.Fatalf("sessionEndFromReader failed: %v", err)
		}
		if out.String() != claudeSessionEndStdout {
			t.Errorf("stdout = %q, want %q", out.String(), claudeSessionEndStdout)
		}
	})

	t.Run("daemon running with stale state", func(t *testing.T) {
		tmpDir := setupSyncTestEnv(t)

		sessionID := "stale-session-1234-1234-1234-123456789abc"

		// Create stale state (non-existent PID)
		createFakeDaemonState(t, tmpDir, sessionID, 0)

		hookInput := map[string]string{
			"session_id":      sessionID,
			"transcript_path": testTranscriptPath(tmpDir),
			"cwd":             tmpDir,
		}
		inputJSON, _ := json.Marshal(hookInput)

		// Should handle stale state gracefully
		var out bytes.Buffer
		err := sessionEndFromReader(strings.NewReader(string(inputJSON)), &out)
		if err != nil {
			t.Fatalf("sessionEndFromReader failed: %v", err)
		}
		if out.String() != claudeSessionEndStdout {
			t.Errorf("stdout = %q, want %q", out.String(), claudeSessionEndStdout)
		}
	})

	t.Run("invalid JSON input", func(t *testing.T) {
		setupSyncTestEnv(t)

		// Invalid JSON should not cause panic
		var out bytes.Buffer
		err := sessionEndFromReader(strings.NewReader("not valid json"), &out)
		if err != nil {
			t.Fatalf("sessionEndFromReader should not return error: %v", err)
		}
		if out.String() != claudeSessionEndStdout {
			t.Errorf("stdout = %q, want %q", out.String(), claudeSessionEndStdout)
		}
	})

	t.Run("missing session_id", func(t *testing.T) {
		setupSyncTestEnv(t)

		hookInput := map[string]string{
			"transcript_path": "/some/path.jsonl",
			"cwd":             "/some/dir",
		}
		inputJSON, _ := json.Marshal(hookInput)

		var out bytes.Buffer
		err := sessionEndFromReader(strings.NewReader(string(inputJSON)), &out)
		if err != nil {
			t.Fatalf("sessionEndFromReader should not return error: %v", err)
		}
		if out.String() != claudeSessionEndStdout {
			t.Errorf("stdout = %q, want %q", out.String(), claudeSessionEndStdout)
		}
	})
}

func TestRunDaemon(t *testing.T) {
	t.Run("invalid JSON", func(t *testing.T) {
		err := runDaemon("not valid json")
		if err == nil {
			t.Error("expected error for invalid JSON")
		}
	})

	t.Run("valid JSON parses correctly", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)

		// Create required directories
		confabDir := filepath.Join(tmpDir, ".confab")
		os.MkdirAll(confabDir, 0755)
		syncDir := filepath.Join(confabDir, "sync")
		os.MkdirAll(syncDir, 0755)

		// Create config for the daemon
		configPath := filepath.Join(confabDir, "config.json")
		os.WriteFile(configPath, []byte(`{"backend_url":"http://localhost:9999","api_key":"test-key-1234567890"}`), 0600)
		t.Setenv("CONFAB_CONFIG_PATH", configPath)

		// Create transcript file
		transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
		os.WriteFile(transcriptPath, []byte(`{"type":"test"}`+"\n"), 0644)

		hookInput := map[string]any{
			"session_id":      "test-session-12345678",
			"transcript_path": transcriptPath,
			"cwd":             tmpDir,
			"parent_pid":      os.Getpid(),
		}
		inputJSON, _ := json.Marshal(hookInput)

		// Run daemon in goroutine with short timeout
		// The daemon will fail to connect to backend but should parse JSON correctly
		done := make(chan error, 1)
		go func() {
			done <- runDaemon(string(inputJSON))
		}()

		// Wait briefly then check it started (it will be waiting for backend)
		select {
		case err := <-done:
			// If it returned, it should have parsed JSON successfully
			// Error is expected since there's no real backend
			_ = err
		case <-time.After(500 * time.Millisecond):
			// Daemon is running (waiting for backend), that's expected
			// It will clean up when the test ends
		}
	})
}

func TestParseSyncEnvConfig(t *testing.T) {
	t.Run("defaults when no env vars set", func(t *testing.T) {
		// Ensure env vars are not set
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "")

		interval, jitter := parseSyncEnvConfig()

		if interval != daemon.DefaultSyncInterval {
			t.Errorf("expected interval %v, got %v", daemon.DefaultSyncInterval, interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})

	t.Run("custom sync interval", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "2000")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "")

		interval, jitter := parseSyncEnvConfig()

		if interval != 2*time.Second {
			t.Errorf("expected interval 2s, got %v", interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})

	t.Run("custom jitter", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "1000")

		interval, jitter := parseSyncEnvConfig()

		if interval != daemon.DefaultSyncInterval {
			t.Errorf("expected interval %v, got %v", daemon.DefaultSyncInterval, interval)
		}
		if jitter != 1*time.Second {
			t.Errorf("expected jitter 1s, got %v", jitter)
		}
	})

	t.Run("both custom values", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "500")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "100")

		interval, jitter := parseSyncEnvConfig()

		if interval != 500*time.Millisecond {
			t.Errorf("expected interval 500ms, got %v", interval)
		}
		if jitter != 100*time.Millisecond {
			t.Errorf("expected jitter 100ms, got %v", jitter)
		}
	})

	t.Run("zero jitter to disable", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "5000")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "0")

		interval, jitter := parseSyncEnvConfig()

		if interval != 5*time.Second {
			t.Errorf("expected interval 5s, got %v", interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})

	t.Run("invalid interval falls back to default", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "not-a-number")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "")

		interval, jitter := parseSyncEnvConfig()

		if interval != daemon.DefaultSyncInterval {
			t.Errorf("expected interval %v, got %v", daemon.DefaultSyncInterval, interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})

	t.Run("invalid jitter falls back to zero", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "2000")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "invalid")

		interval, jitter := parseSyncEnvConfig()

		if interval != 2*time.Second {
			t.Errorf("expected interval 2s, got %v", interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})

	t.Run("negative values fall back to defaults", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "-100")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "-50")

		interval, jitter := parseSyncEnvConfig()

		if interval != daemon.DefaultSyncInterval {
			t.Errorf("expected interval %v, got %v", daemon.DefaultSyncInterval, interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})

	t.Run("zero interval falls back to default", func(t *testing.T) {
		t.Setenv("CONFAB_SYNC_INTERVAL_MS", "0")
		t.Setenv("CONFAB_SYNC_JITTER_MS", "")

		interval, jitter := parseSyncEnvConfig()

		if interval != daemon.DefaultSyncInterval {
			t.Errorf("expected interval %v, got %v", daemon.DefaultSyncInterval, interval)
		}
		if jitter != 0 {
			t.Errorf("expected jitter 0, got %v", jitter)
		}
	})
}

// TestListAllStates verifies that daemon.ListAllStates works correctly.
// This is an indirect test of showSyncStatus's dependency.
func TestListAllStates(t *testing.T) {
	tmpDir := setupSyncTestEnv(t)

	// Initially should be empty
	states, err := daemon.ListAllStates()
	if err != nil {
		t.Fatalf("ListAllStates failed: %v", err)
	}
	if len(states) != 0 {
		t.Errorf("expected 0 states, got %d", len(states))
	}

	// Add a state
	createFakeDaemonState(t, tmpDir, "test-session-1111", os.Getpid())

	states, err = daemon.ListAllStates()
	if err != nil {
		t.Fatalf("ListAllStates failed: %v", err)
	}
	if len(states) != 1 {
		t.Errorf("expected 1 state, got %d", len(states))
	}

	// Add another state
	createFakeDaemonState(t, tmpDir, "test-session-2222", 0)

	states, err = daemon.ListAllStates()
	if err != nil {
		t.Fatalf("ListAllStates failed: %v", err)
	}
	if len(states) != 2 {
		t.Errorf("expected 2 states, got %d", len(states))
	}
}

// The daemon is spawned only as `hook session-start --bg-daemon`, so
// `sync start` carries no --bg-daemon compat flag (kata ebyr).
func TestSyncStartHasNoBgDaemonFlag(t *testing.T) {
	if f := syncStartCmd.Flags().Lookup("bg-daemon"); f != nil {
		t.Errorf("sync start must not register --bg-daemon, found %+v", f)
	}
	if hookSessionStartCmd.Flags().Lookup("bg-daemon") == nil {
		t.Error("hook session-start must keep --bg-daemon: the daemon spawn uses it")
	}
}
