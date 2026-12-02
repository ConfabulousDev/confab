package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/sync"
	"github.com/ConfabulousDev/confab/pkg/types"
)

// These tests verify daemon lifecycle and shutdown behavior via context
// cancellation and Stop(). They do NOT test OS signal handling (SIGTERM/SIGINT)
// because sending real signals affects the entire test process.
//
// OS signal handler placement is verified by code review - see Run() in daemon.go
// where signal.Notify is called early to catch signals during initialization.

// TestDaemonStopsOnContextCancel verifies the daemon exits cleanly on context cancel.
func TestDaemonStopsOnContextCancel(t *testing.T) {
	tmpDir := t.TempDir()

	// Override home directory for test
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// Create transcript file so daemon doesn't wait
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	if err := os.WriteFile(transcriptPath, []byte(`{"type":"system"}`+"\n"), 0644); err != nil {
		t.Fatalf("failed to create transcript: %v", err)
	}

	// Create config so EnsureAuthenticated doesn't fail immediately
	// (it will fail on missing config, but that's OK - we want to test signal handling)
	confabDir := filepath.Join(tmpDir, ".confab")
	os.MkdirAll(confabDir, 0755)
	configPath := filepath.Join(confabDir, "config.json")
	os.WriteFile(configPath, []byte(`{"backend_url":"http://localhost:9999","api_key":"test-key-1234567890"}`), 0600)
	os.Setenv("CONFAB_CONFIG_PATH", configPath)
	defer os.Unsetenv("CONFAB_CONFIG_PATH")

	d := New(Config{
		ExternalID:     "ctx-cancel-test",
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		SyncInterval:   100 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	// Give daemon time to start
	time.Sleep(50 * time.Millisecond)

	// Cancel context
	cancel()

	select {
	case err := <-errCh:
		// Should exit cleanly (nil error from shutdown)
		if err != nil {
			t.Logf("daemon exited with error (expected for this test setup): %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not exit on context cancel")
	}
}

// TestDaemonStopsOnStopChannel verifies the daemon exits when Stop() is called.
func TestDaemonStopsOnStopChannel(t *testing.T) {
	tmpDir := t.TempDir()

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	os.WriteFile(transcriptPath, []byte(`{"type":"system"}`+"\n"), 0644)

	confabDir := filepath.Join(tmpDir, ".confab")
	os.MkdirAll(confabDir, 0755)
	configPath := filepath.Join(confabDir, "config.json")
	os.WriteFile(configPath, []byte(`{"backend_url":"http://localhost:9999","api_key":"test-key-1234567890"}`), 0600)
	os.Setenv("CONFAB_CONFIG_PATH", configPath)
	defer os.Unsetenv("CONFAB_CONFIG_PATH")

	d := New(Config{
		ExternalID:     "stop-channel-test",
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		SyncInterval:   100 * time.Millisecond,
	})

	ctx := context.Background()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	time.Sleep(50 * time.Millisecond)

	// Call Stop()
	d.Stop()

	select {
	case <-errCh:
		// Success - daemon exited
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not exit on Stop()")
	}
}

// TestStopIdempotent verifies that Stop() can be called multiple times without panicking.
func TestStopIdempotent(t *testing.T) {
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test-session.jsonl")
	os.WriteFile(transcriptPath, []byte(`{"type":"user"}`+"\n"), 0644)

	d := New(Config{
		ExternalID:     "stop-idempotent-test",
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		SyncInterval:   100 * time.Millisecond,
	})

	ctx := context.Background()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	time.Sleep(50 * time.Millisecond)

	// Call Stop() multiple times - should not panic
	d.Stop()
	d.Stop()
	d.Stop()

	select {
	case <-errCh:
		// Success - daemon exited
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not exit on Stop()")
	}
}

// TestWaitForTranscriptRespectsContext verifies waitForTranscript exits on context cancel.
// This is an internal test to ensure signals/context are checked during the wait loop.
func TestWaitForTranscriptRespectsContext(t *testing.T) {
	tmpDir := t.TempDir()

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// DON'T create transcript - we want it to wait
	transcriptPath := filepath.Join(tmpDir, "nonexistent", "transcript.jsonl")

	// Create config
	confabDir := filepath.Join(tmpDir, ".confab")
	os.MkdirAll(confabDir, 0755)
	configPath := filepath.Join(confabDir, "config.json")
	os.WriteFile(configPath, []byte(`{"backend_url":"http://localhost:9999","api_key":"test-key-1234567890"}`), 0600)
	os.Setenv("CONFAB_CONFIG_PATH", configPath)
	defer os.Unsetenv("CONFAB_CONFIG_PATH")

	d := New(Config{
		ExternalID:     "wait-ctx-test",
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		SyncInterval:   100 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	// Give daemon time to enter waitForTranscript
	time.Sleep(100 * time.Millisecond)

	// Cancel context while waiting for transcript
	cancel()

	select {
	case err := <-errCh:
		if err == nil {
			t.Error("expected error when context cancelled during waitForTranscript")
		}
		// Should mention context or waiting
		t.Logf("daemon exited with: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not exit when context cancelled during waitForTranscript")
	}
}

// TestWaitForTranscriptRespectsStopChannel verifies waitForTranscript exits on Stop().
func TestWaitForTranscriptRespectsStopChannel(t *testing.T) {
	tmpDir := t.TempDir()

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// DON'T create transcript
	transcriptPath := filepath.Join(tmpDir, "nonexistent", "transcript.jsonl")

	confabDir := filepath.Join(tmpDir, ".confab")
	os.MkdirAll(confabDir, 0755)
	configPath := filepath.Join(confabDir, "config.json")
	os.WriteFile(configPath, []byte(`{"backend_url":"http://localhost:9999","api_key":"test-key-1234567890"}`), 0600)
	os.Setenv("CONFAB_CONFIG_PATH", configPath)
	defer os.Unsetenv("CONFAB_CONFIG_PATH")

	d := New(Config{
		ExternalID:     "wait-stop-test",
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		SyncInterval:   100 * time.Millisecond,
	})

	ctx := context.Background()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	// Give daemon time to enter waitForTranscript
	time.Sleep(100 * time.Millisecond)

	// Stop while waiting for transcript
	d.Stop()

	select {
	case err := <-errCh:
		if err == nil {
			t.Error("expected error when stopped during waitForTranscript")
		}
		t.Logf("daemon exited with: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not exit when stopped during waitForTranscript")
	}
}

func TestWriteInboxEvent(t *testing.T) {
	tmpDir := t.TempDir()
	inboxPath := filepath.Join(tmpDir, "test.inbox.jsonl")

	hookInput := &types.ClaudeHookInput{
		SessionID:      "test-session-123",
		TranscriptPath: "/path/to/transcript.jsonl",
		CWD:            "/work/dir",
		Reason:         "test_reason",
		HookEventName:  "SessionEnd",
	}

	// Write event
	err := writeInboxEvent(inboxPath, "session_end", hookInput)
	if err != nil {
		t.Fatalf("failed to write inbox event: %v", err)
	}

	// Verify file exists
	data, err := os.ReadFile(inboxPath)
	if err != nil {
		t.Fatalf("failed to read inbox file: %v", err)
	}

	// Parse and verify
	var event types.InboxEvent
	if err := json.Unmarshal(data[:len(data)-1], &event); err != nil { // -1 to remove newline
		t.Fatalf("failed to parse inbox event: %v", err)
	}

	if event.Type != "session_end" {
		t.Errorf("expected Type 'session_end', got %q", event.Type)
	}
	if event.HookInput == nil {
		t.Fatal("expected ClaudeHookInput to be set")
	}
	if event.HookInput.SessionID != "test-session-123" {
		t.Errorf("expected SessionID 'test-session-123', got %q", event.HookInput.SessionID)
	}
	if event.HookInput.Reason != "test_reason" {
		t.Errorf("expected Reason 'test_reason', got %q", event.HookInput.Reason)
	}
}

func TestWriteInboxEvent_MultipleEvents(t *testing.T) {
	tmpDir := t.TempDir()
	inboxPath := filepath.Join(tmpDir, "test.inbox.jsonl")

	// Write multiple events
	for i := 0; i < 3; i++ {
		hookInput := &types.ClaudeHookInput{
			SessionID: "session-" + string(rune('A'+i)),
			Reason:    "reason-" + string(rune('1'+i)),
		}
		if err := writeInboxEvent(inboxPath, "session_end", hookInput); err != nil {
			t.Fatalf("failed to write event %d: %v", i, err)
		}
	}

	// Read and count lines
	data, _ := os.ReadFile(inboxPath)
	lines := 0
	for _, b := range data {
		if b == '\n' {
			lines++
		}
	}
	if lines != 3 {
		t.Errorf("expected 3 lines, got %d", lines)
	}
}

func TestDaemon_ReadInboxEvents(t *testing.T) {
	tmpDir := t.TempDir()

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	// Create sync dir
	syncDir := filepath.Join(tmpDir, ".confab", "sync")
	os.MkdirAll(syncDir, 0755)

	// Create a daemon with state
	d := &Daemon{
		externalID: "inbox-read-test",
		state:      NewStateForProvider("", "inbox-read-test", "/path", "/cwd", 0),
	}

	// Write some events to inbox
	hookInput1 := &types.ClaudeHookInput{SessionID: "session-1", Reason: "reason1"}
	hookInput2 := &types.ClaudeHookInput{SessionID: "session-2", Reason: "reason2"}
	writeInboxEvent(d.state.InboxPath, "session_end", hookInput1)
	writeInboxEvent(d.state.InboxPath, "other_event", hookInput2)

	// Read events
	events := d.readInboxEvents()

	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}

	if events[0].Type != "session_end" {
		t.Errorf("expected first event type 'session_end', got %q", events[0].Type)
	}
	if events[0].HookInput.Reason != "reason1" {
		t.Errorf("expected first event reason 'reason1', got %q", events[0].HookInput.Reason)
	}

	if events[1].Type != "other_event" {
		t.Errorf("expected second event type 'other_event', got %q", events[1].Type)
	}
}

func TestDaemon_ReadInboxEvents_NoFile(t *testing.T) {
	tmpDir := t.TempDir()

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

	d := &Daemon{
		externalID: "no-inbox-test",
		state:      NewStateForProvider("", "no-inbox-test", "/path", "/cwd", 0),
	}

	// Should return nil when inbox doesn't exist
	events := d.readInboxEvents()
	if events != nil {
		t.Errorf("expected nil events when inbox doesn't exist, got %v", events)
	}
}

// TestDaemonRecoversFromAuthErrorDuringInit verifies that when Init() fails with 401,
// the daemon resets the engine and picks up new credentials on the next cycle.
//
// It waits on requests the mock server observes, not on wall-clock sleeps: a
// fixed 100ms wait for the first request failed about a third of the time
// under CPU + fsync load, because the daemon saves its state file before it
// first contacts the backend (kata c8bv).
func TestDaemonRecoversFromAuthErrorDuringInit(t *testing.T) {
	const (
		badAuth  = "Bearer cfb_bad_key_1234567890123456789012345678"
		goodAuth = "Bearer cfb_good_key_123456789012345678901234567"
	)

	// Track which API key was used in requests
	var requestedKeys []string
	var keyMu stdsync.Mutex
	keysUsed := func() []string {
		keyMu.Lock()
		defer keyMu.Unlock()
		return append([]string(nil), requestedKeys...)
	}

	// Closed on the first request carrying each key.
	badKeySeen := make(chan struct{})
	goodKeySeen := make(chan struct{})
	var badOnce, goodOnce stdsync.Once

	// Mock server that rejects "bad-key" but accepts "good-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		keyMu.Lock()
		requestedKeys = append(requestedKeys, auth)
		keyMu.Unlock()

		// Reject bad key with 401
		if auth == badAuth {
			badOnce.Do(func() { close(badKeySeen) })
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error": "Invalid API key"}`))
			return
		}
		if auth == goodAuth {
			goodOnce.Do(func() { close(goodKeySeen) })
		}

		// Accept good key
		switch r.URL.Path {
		case "/api/v1/sync/init":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(sync.InitResponse{
				SessionID: "test-session",
				Files:     map[string]sync.FileState{},
			})
		case "/api/v1/sync/chunk":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(sync.ChunkResponse{LastSyncedLine: 1})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tmpDir := t.TempDir()

	// Set up config with BAD key initially
	confabDir := filepath.Join(tmpDir, ".confab")
	os.MkdirAll(confabDir, 0755)
	configPath := filepath.Join(confabDir, "config.json")
	badConfig := fmt.Sprintf(`{"backend_url":"%s","api_key":"cfb_bad_key_1234567890123456789012345678"}`, server.URL)
	os.WriteFile(configPath, []byte(badConfig), 0600)
	t.Setenv("CONFAB_CONFIG_PATH", configPath)
	t.Setenv("HOME", tmpDir)

	// Create transcript file
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	os.WriteFile(transcriptPath, []byte(`{"type":"user","message":"hello"}`+"\n"), 0644)

	d := New(Config{
		ExternalID:         "auth-recovery-test",
		TranscriptPath:     transcriptPath,
		CWD:                tmpDir,
		SyncInterval:       50 * time.Millisecond, // Fast for testing
		SyncIntervalJitter: 0,                     // No jitter for predictable timing
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	// Wait for the daemon to try init with the bad key (rejected with 401).
	select {
	case <-badKeySeen:
	case <-time.After(daemonWaitTimeout):
		t.Fatalf("expected a request with the bad key within %v. Keys used: %v", daemonWaitTimeout, keysUsed())
	}

	// Update config with GOOD key (simulates user running "confab login").
	// Only now, so the daemon has really failed auth before the key changes.
	goodConfig := fmt.Sprintf(`{"backend_url":"%s","api_key":"cfb_good_key_123456789012345678901234567"}`, server.URL)
	if err := os.WriteFile(configPath, []byte(goodConfig), 0600); err != nil {
		t.Fatalf("failed to write good config: %v", err)
	}

	// Wait for the daemon to retry with the new key.
	select {
	case <-goodKeySeen:
	case <-time.After(daemonWaitTimeout):
		t.Errorf("daemon never picked up the new API key within %v. Keys used: %v", daemonWaitTimeout, keysUsed())
	}

	// Stop daemon
	cancel()
	<-errCh

	t.Logf("API keys used in order: %v", keysUsed())
}

// TestShutdownTimeout verifies that shutdown doesn't hang when the backend is
// slow during the final sync goroutine. The slowness is exercised through the
// session_end event send, which runs in that goroutine after the final SyncAll
// and under the same shutdownTimeout.
//
// It asserts behaviour, not an upper wall-clock bound: Run must return while
// the backend is still holding the request, which can only happen through the
// timeout. A bound of "timeout + slack" flakes on a CPU-throttled runner
// (kata kczs).
func TestShutdownTimeout(t *testing.T) {
	// Save and restore the original timeout
	originalTimeout := shutdownTimeout
	shutdownTimeout = 200 * time.Millisecond
	defer func() { shutdownTimeout = originalTimeout }()

	var chunkCount, eventCount atomic.Int32
	eventArrived := make(chan struct{})  // closed when the first event request arrives
	eventReturned := make(chan struct{}) // closed when that request's handler returns
	release := make(chan struct{})       // closed by the test to unblock the handler

	// Mock server: init and chunk are fast, the session_end event never
	// completes until the test releases it.
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/sync/init":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(sync.InitResponse{
				SessionID: "test-session",
				Files:     map[string]sync.FileState{},
			})
		case "/api/v1/sync/chunk":
			chunkCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(sync.ChunkResponse{LastSyncedLine: 1})
		case "/api/v1/sync/event":
			// Client retries can hit this more than once; only the first
			// request drives the channels.
			if eventCount.Add(1) == 1 {
				close(eventArrived)
				defer close(eventReturned)
			}
			// Also return when the request is abandoned, so a failed test
			// can't hang slowServer.Close().
			select {
			case <-release:
			case <-r.Context().Done():
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(sync.EventResponse{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	// Deferred calls run in reverse order: release the handler first, because
	// Close waits for in-flight handlers.
	defer slowServer.Close()
	defer close(release)

	tmpDir := t.TempDir()

	// Set up config pointing to slow server
	confabDir := filepath.Join(tmpDir, ".confab")
	os.MkdirAll(confabDir, 0755)
	configPath := filepath.Join(confabDir, "config.json")
	configJSON := fmt.Sprintf(`{"backend_url":"%s","api_key":"test-api-key-12345678"}`, slowServer.URL)
	os.WriteFile(configPath, []byte(configJSON), 0600)
	t.Setenv("CONFAB_CONFIG_PATH", configPath)
	t.Setenv("HOME", tmpDir)

	// Create transcript file with content to sync
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	os.WriteFile(transcriptPath, []byte(`{"type":"user","message":"hello"}`+"\n"), 0644)

	const externalID = "shutdown-timeout-test"
	d := New(Config{
		ExternalID:     externalID,
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		SyncInterval:   10 * time.Second, // Long interval so only the initial and final syncs run
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	// Wait for the initial sync to start. Once a chunk request has been served
	// the main loop is inside its first tick, so the Stop below is only handled
	// after init and that sync have returned: the engine is initialized at
	// shutdown and the final sync goroutine runs. Poll instead of sleeping a
	// fixed amount, so a loaded machine can't eat the margin.
	deadline := time.Now().Add(10 * time.Second)
	for chunkCount.Load() == 0 {
		if time.Now().After(deadline) {
			cancel()
			<-errCh
			t.Fatal("timed out waiting for the initial sync to upload a chunk")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Queue a session_end event so the final sync goroutine has a request the
	// backend will hold. This is the path Run stores in d.state.InboxPath.
	inboxPath, err := GetInboxPathForProvider(d.providerName, externalID)
	if err != nil {
		t.Fatalf("failed to resolve inbox path: %v", err)
	}
	hookInput := &types.ClaudeHookInput{
		SessionID:      externalID,
		TranscriptPath: transcriptPath,
		CWD:            tmpDir,
		Reason:         "test",
		HookEventName:  "SessionEnd",
	}
	if err := writeInboxEvent(inboxPath, "session_end", hookInput); err != nil {
		t.Fatalf("failed to write inbox event: %v", err)
	}

	// Trigger shutdown
	shutdownStart := time.Now()
	d.Stop()

	// Hang guard only; deliberately far above shutdownTimeout.
	select {
	case <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown hung - timeout did not work")
	}
	elapsed := time.Since(shutdownStart)
	t.Logf("shutdown completed in %v (timeout was %v)", elapsed, shutdownTimeout)

	// Run returned while the backend still holds the event request, so
	// shutdown ended through the timeout rather than a finished final sync.
	select {
	case <-eventReturned:
		t.Error("session_end request completed before shutdown returned; shutdown did not go through the timeout")
	default:
	}
	// A lower bound can't flake under load: the timer starts after Stop.
	if elapsed < shutdownTimeout {
		t.Errorf("shutdown took %v, expected at least the %v timeout", elapsed, shutdownTimeout)
	}

	// The final sync goroutine did reach the slow call. It keeps running after
	// the timeout, so on a stalled machine the request may arrive after Run
	// returned; wait for it rather than checking once.
	select {
	case <-eventArrived:
	case <-time.After(10 * time.Second):
		t.Error("session_end request never reached the backend; the slow final-sync path was not exercised")
	}
}

// =================================================================================================
// Codex-aware state keying (CF-387). The Codex hook handler walks subagent
// SessionStart events up to the root before calling spawn, so by the time
// state files get written, the externalID is always the root's. These
// tests pin that contract: Codex state files are stored under the codex
// provider namespace using ROOT UUID as the key, with provider isolation
// from Claude.
// =================================================================================================

func TestDaemon_StateFileKeyedByRootUUID_NotFiringSessionUUID(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	rootUUID := "11111111-1111-1111-1111-111111111111"
	state := NewStateForProvider("codex", rootUUID, "/work/rollout-root.jsonl", "/work", 0)
	state.PID = 1234
	if err := state.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	got, err := GetStatePathForProvider("codex", rootUUID)
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	if _, err := os.Stat(got); err != nil {
		t.Errorf("state file not at %q: %v", got, err)
	}
}

func TestDaemon_LoadStateByRootUUID_FindsExistingDaemon(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	rootUUID := "22222222-2222-2222-2222-222222222222"
	original := NewStateForProvider("codex", rootUUID, "/work/rollout-root.jsonl", "/work", 0)
	original.PID = os.Getpid() // alive
	if err := original.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := LoadStateForProvider("codex", rootUUID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded == nil {
		t.Fatal("LoadStateForProvider returned nil")
	}
	if loaded.ExternalID != rootUUID {
		t.Errorf("external_id = %q, want %q", loaded.ExternalID, rootUUID)
	}
	if loaded.Provider != "codex" {
		t.Errorf("provider = %q, want codex", loaded.Provider)
	}
	if !loaded.IsDaemonRunning() {
		t.Error("expected daemon to look alive (PID = self)")
	}
}

func TestDaemon_StateProviderIsolation_ClaudeAndCodexCoexist(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	sharedID := "33333333-3333-3333-3333-333333333333"
	claudeState := NewStateForProvider("claude-code", sharedID, "/work/transcript.jsonl", "/work", 0)
	claudeState.PID = 1111
	if err := claudeState.Save(); err != nil {
		t.Fatalf("save claude: %v", err)
	}
	codexState := NewStateForProvider("codex", sharedID, "/work/rollout-root.jsonl", "/work", 0)
	codexState.PID = 2222
	if err := codexState.Save(); err != nil {
		t.Fatalf("save codex: %v", err)
	}

	gotClaude, err := LoadStateForProvider("claude-code", sharedID)
	if err != nil || gotClaude == nil {
		t.Fatalf("load claude: %v %v", err, gotClaude)
	}
	gotCodex, err := LoadStateForProvider("codex", sharedID)
	if err != nil || gotCodex == nil {
		t.Fatalf("load codex: %v %v", err, gotCodex)
	}
	if gotClaude.PID == gotCodex.PID {
		t.Errorf("provider state files crossed wires (both PID=%d)", gotClaude.PID)
	}
	if gotClaude.TranscriptPath == gotCodex.TranscriptPath {
		t.Errorf("provider state files crossed wires (both transcript=%q)", gotClaude.TranscriptPath)
	}
}

// CF-549 R6 — monitorParent tests --------------------------------------------

// TestMonitorParentSignalsOnDeath asserts the monitor closes
// parentDeathCh when it observes the parent PID is no longer alive.
// Uses a sentinel "dead" PID (999999 is well above the usual PID range
// on Linux/macOS), so the very first tick should detect death.
func TestMonitorParentSignalsOnDeath(t *testing.T) {
	origInterval := parentCheckInterval
	parentCheckInterval = 50 * time.Millisecond
	defer func() { parentCheckInterval = origInterval }()

	d := &Daemon{
		parentPID:     999999, // very unlikely to be a live process
		stopCh:        make(chan struct{}),
		parentDeathCh: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go d.monitorParent(ctx)

	select {
	case <-d.parentDeathCh:
		// success
	case <-time.After(1 * time.Second):
		t.Fatal("monitorParent did not signal within 1s")
	}
}

// TestMonitorParentExitsOnStop asserts the monitor returns when stopCh
// closes and does NOT close parentDeathCh (the daemon is shutting down
// for a different reason; closing parentDeathCh would race-rebrand the
// shutdown reason).
func TestMonitorParentExitsOnStop(t *testing.T) {
	d := &Daemon{
		parentPID:     os.Getpid(), // alive
		stopCh:        make(chan struct{}),
		parentDeathCh: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		d.monitorParent(ctx)
		close(done)
	}()

	close(d.stopCh)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("monitorParent did not exit within 2s of stopCh close")
	}

	select {
	case <-d.parentDeathCh:
		t.Fatal("parentDeathCh closed despite stop-driven exit; would mislabel shutdown reason")
	default:
		// success
	}
}

// TestMonitorParentExitsOnContext asserts the monitor returns when its
// context is cancelled, again without closing parentDeathCh.
func TestMonitorParentExitsOnContext(t *testing.T) {
	d := &Daemon{
		parentPID:     os.Getpid(),
		stopCh:        make(chan struct{}),
		parentDeathCh: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		d.monitorParent(ctx)
		close(done)
	}()

	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("monitorParent did not exit within 2s of context cancel")
	}

	select {
	case <-d.parentDeathCh:
		t.Fatal("parentDeathCh closed despite ctx-driven exit")
	default:
		// success
	}
}

// TestNewDaemonHasParentDeathChannel asserts the Daemon constructor
// initializes parentDeathCh so the main loop's select on it is safe
// even when monitorParent is never started (parentPID == 0). Closing a
// nil channel panics; receiving from one blocks forever, which is fine,
// but the field must be non-nil to satisfy the select{} ergonomics
// across the existing test code.
func TestNewDaemonHasParentDeathChannel(t *testing.T) {
	d := New(Config{ExternalID: "test-no-parent", ParentPID: 0})
	if d.parentDeathCh == nil {
		t.Fatal("New() should initialize parentDeathCh; nil channel breaks the main-loop select")
	}
	// Sanity: a non-nil unbuffered channel should not be closed.
	select {
	case <-d.parentDeathCh:
		t.Fatal("freshly-constructed daemon has a closed parentDeathCh")
	default:
	}
}
