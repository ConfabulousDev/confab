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

	"github.com/ConfabulousDev/confab/pkg/codextest"
	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/opencodetest"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/types"
)

// runCodexSessionStart wraps the unified sessionStartFromReader with the
// Codex provider selected and a throwaway response writer. Tests don't
// inspect the hook response.
func runCodexSessionStart(t *testing.T, in []byte) error {
	t.Helper()
	return runCodexSessionStartRaw(t, in)
}

// runCodexSessionStartRaw accepts the raw payload bytes (callers that
// build the JSON ad-hoc).
func runCodexSessionStartRaw(t *testing.T, in []byte) error {
	t.Helper()
	orig := hookProviderName
	hookProviderName = provider.NameCodex
	defer func() { hookProviderName = orig }()
	return sessionStartFromReader(bytes.NewReader(in), io.Discard)
}

// codexHookInputJSON builds a Codex SessionStart hook payload for sessionID
// pointing at rolloutPath. cwd is fixed; tests don't care about it.
func codexHookInputJSON(t *testing.T, sessionID, rolloutPath string) []byte {
	t.Helper()
	b, err := json.Marshal(types.CodexHookInput{
		SessionID:      sessionID,
		TranscriptPath: rolloutPath,
		CWD:            "/work",
		HookEventName:  "SessionStart",
		Source:         "startup",
	})
	if err != nil {
		t.Fatalf("marshal hook input: %v", err)
	}
	return b
}

// setupCodexHookEnv combines the codextest fixture with the shared
// home + state-dir env wiring needed for daemon state files.
// CONFAB_CODEX_DIR is already set by codextest.NewFixture; we still need
// HOME so daemon.NewStateForProvider can write under ~/.confab/sync.
func setupCodexHookEnv(t *testing.T) (*codextest.Fixture, string) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	if err := os.MkdirAll(filepath.Join(tmpHome, ".confab", "sync"), 0o700); err != nil {
		t.Fatalf("mkdir sync dir: %v", err)
	}
	return codextest.NewFixture(t), tmpHome
}

func TestCodexHook_FiringSessionIsRoot_SpawnsDaemonForItself(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-aaa")
	rootID := root.ThreadUUID()

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := codexHookInputJSON(t, rootID, root.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn to be called for a root")
	}
	if captured.ExternalID != rootID {
		t.Errorf("session = %q, want root %q", captured.ExternalID, rootID)
	}
	if captured.TranscriptPath != root.Path() {
		t.Errorf("transcript = %q, want %q", captured.TranscriptPath, root.Path())
	}
}

func TestCodexHook_FiringSessionIsDirectChild_WalksUpToRoot_SpawnsDaemonForRoot(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-bbb")
	child := fixture.AddSubagent(root.ThreadUUID(), "child-bbb",
		codextest.SubagentOpts{AgentRole: "worker"})

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := codexHookInputJSON(t, child.ThreadUUID(), child.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn to be called")
	}
	if captured.ExternalID != root.ThreadUUID() {
		t.Errorf("daemon spawned for %q, want root %q", captured.ExternalID, root.ThreadUUID())
	}
	if captured.TranscriptPath != root.Path() {
		t.Errorf("transcript path not rewritten: got %q, want %q",
			captured.TranscriptPath, root.Path())
	}
}

// TestCodexHook_UnsafeRootIDFromStateDB_SpawnsForFiringSession (kata zeqq):
// the root id WalkUpToRoot reads from Codex's SQLite becomes the daemon's
// session id and a state-file path component. An id that fails
// ValidateSessionID must not reach the spawn; the walk degrades to the
// firing session instead.
func TestCodexHook_UnsafeRootIDFromStateDB_SpawnsForFiringSession(t *testing.T) {
	fixture, _ := setupCodexHookEnv(t)
	firing := fixture.AddSubagentNoEdge(t, "firing-unsafe-parent",
		codextest.SubagentOpts{ThreadSource: "user"}).WithSessionMeta("/work")
	fixture.InsertEdge("../../evil", firing.ThreadUUID())
	launches := captureSpawns(t)

	if err := runCodexSessionStart(t, codexHookInputJSON(t, firing.ThreadUUID(), firing.Path())); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if len(*launches) != 1 {
		t.Fatalf("expected one daemon for the firing session, got %+v", *launches)
	}
	if got := (*launches)[0]; got.ExternalID != firing.ThreadUUID() || got.TranscriptPath != firing.Path() {
		t.Errorf("daemon launched for (%q, %q), want the firing session (%q, %q), never an unsafe root id",
			got.ExternalID, got.TranscriptPath, firing.ThreadUUID(), firing.Path())
	}
}

func TestCodexHook_FiringSessionIsGrandchild_WalksUpToTopMostRoot(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-ccc")
	child := fixture.AddSubagent(root.ThreadUUID(), "child-ccc",
		codextest.SubagentOpts{AgentRole: "mid"})
	grand := fixture.AddSubagent(child.ThreadUUID(), "grand-ccc",
		codextest.SubagentOpts{AgentRole: "leaf"})

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := codexHookInputJSON(t, grand.ThreadUUID(), grand.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn to be called")
	}
	if captured.ExternalID != root.ThreadUUID() {
		t.Errorf("daemon spawned for %q, want top-most root %q",
			captured.ExternalID, root.ThreadUUID())
	}
	if captured.TranscriptPath != root.Path() {
		t.Errorf("transcript path = %q, want top-most root %q",
			captured.TranscriptPath, root.Path())
	}
}

func TestCodexHook_RootDaemonAlreadyRunning_HookExitsWithoutSpawning(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-ddd")
	child := fixture.AddSubagent(root.ThreadUUID(), "child-ddd", codextest.SubagentOpts{})

	// Daemon already running for the root.
	state := daemon.NewStateForProvider(provider.NameCodex, root.ThreadUUID(),
		root.Path(), "/work", 0)
	state.PID = os.Getpid()
	if err := state.Save(); err != nil {
		t.Fatalf("save state: %v", err)
	}

	var spawnCalled bool
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		spawnCalled = true
		return nil
	}

	in := codexHookInputJSON(t, child.ThreadUUID(), child.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if spawnCalled {
		t.Error("expected hook to be a no-op when root daemon is already running")
	}
}

func TestCodexHook_DaemonStateExistsButDaemonDead_CleansStaleStateAndSpawns(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-eee")

	// Stale state pointing at an obviously-dead PID.
	state := daemon.NewStateForProvider(provider.NameCodex, root.ThreadUUID(),
		root.Path(), "/work", 0)
	state.PID = 999999
	if err := state.Save(); err != nil {
		t.Fatalf("save stale state: %v", err)
	}

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := codexHookInputJSON(t, root.ThreadUUID(), root.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn when previous daemon is dead")
	}
	if captured.ExternalID != root.ThreadUUID() {
		t.Errorf("session = %q, want %q", captured.ExternalID, root.ThreadUUID())
	}
}

func TestCodexHook_EdgeRaceWithRetry_EdgeAppearsMidWait_RoutesCorrectly(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	provider.SetWalkUpRetryForTest(10, time.Millisecond)
	defer provider.ResetWalkUpRetryForTest()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-fff")
	// Subagent thread row exists, but the parent edge is committed only
	// before the first retry, so the initial lookup misses it (the
	// spawn-vs-edge race). Driving the insert from the retry loop instead of
	// a timer keeps this deterministic on loaded runners (kata byhh).
	subOpts := codextest.SubagentOpts{AgentRole: "lagged", ThreadSource: "agent"}
	child := fixture.AddSubagentNoEdge(t, "child-fff", subOpts)
	var retries []int
	provider.SetWalkUpBeforeRetryHookForTest(func(attempt int) {
		retries = append(retries, attempt)
		if attempt == 2 {
			fixture.InsertEdge(root.ThreadUUID(), child.ThreadUUID())
		}
	})

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := codexHookInputJSON(t, child.ThreadUUID(), child.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn after retry")
	}
	if captured.ExternalID != root.ThreadUUID() {
		t.Errorf("session = %q, want root %q after edge race resolved",
			captured.ExternalID, root.ThreadUUID())
	}
	if len(retries) != 1 || retries[0] != 2 {
		t.Errorf("retry attempts = %v, want [2] (first lookup missed, first retry found the edge)", retries)
	}
}

func TestCodexHook_EdgeRaceExhausted_TreatsFiringSessionAsRoot(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	provider.SetWalkUpRetryForTest(2, 5*time.Millisecond)
	defer provider.ResetWalkUpRetryForTest()

	fixture, _ := setupCodexHookEnv(t)
	// Thread row exists but no parent edge will ever appear.
	orphan := fixture.AddSubagentNoEdge(t, "orphan-ggg",
		codextest.SubagentOpts{AgentRole: "orphan", ThreadSource: "agent"})

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := codexHookInputJSON(t, orphan.ThreadUUID(), orphan.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn even when retries exhaust")
	}
	if captured.ExternalID != orphan.ThreadUUID() {
		t.Errorf("session = %q, want firing thread %q (treated as root after retry exhaustion)",
			captured.ExternalID, orphan.ThreadUUID())
	}
	if captured.TranscriptPath != orphan.Path() {
		t.Errorf("transcript = %q, want %q", captured.TranscriptPath, orphan.Path())
	}
}

func TestCodexHook_StateDBAbsent_DegradesToFiringSessionAsRoot(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	// No fixture — point the provider at a directory with no state_*.sqlite.
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	codexDir := filepath.Join(tmpHome, ".codex")
	if err := os.MkdirAll(filepath.Join(codexDir, "sessions"), 0o700); err != nil {
		t.Fatalf("mkdir codex dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpHome, ".confab", "sync"), 0o700); err != nil {
		t.Fatalf("mkdir sync dir: %v", err)
	}
	t.Setenv(provider.CodexStateDirEnv, codexDir)
	t.Setenv(provider.CodexStateDBEnv, "")
	provider.ResetStateDBPathCacheForTest()
	defer provider.ResetStateDBPathCacheForTest()

	// Hand-crafted rollout path that satisfies ValidateRolloutPath.
	rolloutPath := codexTestRolloutPath(tmpHome, "11111111-1111-1111-1111-111111111111")
	if err := os.MkdirAll(filepath.Dir(rolloutPath), 0o700); err != nil {
		t.Fatalf("mkdir rollout: %v", err)
	}
	if err := os.WriteFile(rolloutPath, []byte{}, 0o600); err != nil {
		t.Fatalf("write rollout: %v", err)
	}

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	sessionID := "11111111-1111-1111-1111-111111111111"
	// rollout file is empty → ReadSessionInfo returns the default (IsUserSession==true);
	// daemon spawn proceeds. With no state DB present, WalkUpToRoot degrades to
	// "firing session is its own root".
	if err := runCodexSessionStartRaw(t,
		codexHookInputJSON(t, sessionID, rolloutPath)); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn even with no state DB")
	}
	if captured.ExternalID != sessionID {
		t.Errorf("session = %q, want firing UUID %q", captured.ExternalID, sessionID)
	}
}

// (sanity) Confirm the hook handler emits a response on stdout even when
// the resolved root's daemon is already running. We don't assert on the
// response body (the Codex hook is fire-and-forget), only that no panic
// or hang occurs.
// TestCodexHook_EnsuresCodexSkills guards the adoption path: when Codex
// hooks are installed, SessionStart should keep bundled Codex skills present
// without leaking Claude skill files for Codex-only users.
func TestCodexHook_EnsuresCodexSkills(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()
	spawnDaemonFunc = func(launch *daemonLaunchInput) error { return nil }

	fixture, tmpHome := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-no-skills")

	in := codexHookInputJSON(t, root.ThreadUUID(), root.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}

	for _, skill := range []string{"retro"} {
		claudePath := filepath.Join(tmpHome, ".claude", "skills", skill)
		if _, err := os.Stat(claudePath); err == nil {
			t.Errorf("Codex SessionStart leaked Claude skill into %s", claudePath)
		}

		codexPath := filepath.Join(fixture.Dir, "skills", skill, "SKILL.md")
		if _, err := os.Stat(codexPath); err != nil {
			t.Errorf("Codex SessionStart did not install Codex skill %s: %v", codexPath, err)
		}
	}
}

// --- OpenCode session-start helpers ---

func runOpencodeSessionStart(t *testing.T, in []byte) error {
	t.Helper()
	orig := hookProviderName
	hookProviderName = provider.NameOpencode
	defer func() { hookProviderName = orig }()
	return sessionStartFromReader(bytes.NewReader(in), io.Discard)
}

func opencodeHookInputJSON(t *testing.T, sessionID string) []byte {
	t.Helper()
	b, err := json.Marshal(types.OpenCodeHookInput{
		SessionID: sessionID,
		CWD:       "/work/opencode",
	})
	if err != nil {
		t.Fatalf("marshal hook input: %v", err)
	}
	return b
}

// --- OpenCode session-start tests ---

func TestOpencodeHook_SessionStart_SpawnsDaemon(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	syncDir := filepath.Join(tmpHome, ".confab", "sync")
	if err := os.MkdirAll(syncDir, 0700); err != nil {
		t.Fatalf("mkdir sync dir: %v", err)
	}

	var captured *daemonLaunchInput
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		captured = launch
		return nil
	}

	in := opencodeHookInputJSON(t, "oc-session-0199")
	if err := runOpencodeSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if captured == nil {
		t.Fatal("expected spawn to be called")
	}
	if captured.ExternalID != "oc-session-0199" {
		t.Errorf("session = %q, want %q", captured.ExternalID, "oc-session-0199")
	}
	if captured.TranscriptPath != "" {
		t.Errorf("TranscriptPath = %q, want \"\"", captured.TranscriptPath)
	}
	if captured.CWD != "/work/opencode" {
		t.Errorf("CWD = %q, want %q", captured.CWD, "/work/opencode")
	}
}

func TestOpencodeHook_SessionStart_NoDuplicateSpawn(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	syncDir := filepath.Join(tmpHome, ".confab", "sync", provider.NameOpencode)
	if err := os.MkdirAll(syncDir, 0700); err != nil {
		t.Fatalf("mkdir sync dir: %v", err)
	}

	sessionID := "oc-session-duplicate"
	state := daemon.NewStateForProvider(provider.NameOpencode, sessionID, "", "/work/opencode", 0)
	state.PID = os.Getpid()
	if err := state.Save(); err != nil {
		t.Fatalf("save state: %v", err)
	}

	var spawnCalled bool
	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		spawnCalled = true
		return nil
	}

	in := opencodeHookInputJSON(t, sessionID)
	if err := runOpencodeSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if spawnCalled {
		t.Error("expected hook to be a no-op when daemon is already running")
	}
}

func TestCodexHook_RespondsWithoutPanic_WhenNoSpawn(t *testing.T) {
	origSpawn := spawnDaemonFunc
	defer func() { spawnDaemonFunc = origSpawn }()

	fixture, _ := setupCodexHookEnv(t)
	root := fixture.AddRoot("root-hhh")

	state := daemon.NewStateForProvider(provider.NameCodex, root.ThreadUUID(),
		root.Path(), "/work", 0)
	state.PID = os.Getpid()
	if err := state.Save(); err != nil {
		t.Fatalf("save state: %v", err)
	}

	spawnDaemonFunc = func(launch *daemonLaunchInput) error {
		t.Fatal("should not spawn when daemon already running")
		return nil
	}

	in := codexHookInputJSON(t, root.ThreadUUID(), root.Path())
	if err := runCodexSessionStart(t, in); err != nil {
		t.Fatalf("hook: %v", err)
	}
	// Sanity: hook input was valid (no malformed-path errors swallowed).
	if !strings.HasSuffix(root.Path(), ".jsonl") {
		t.Errorf("fixture path looks wrong: %q", root.Path())
	}
}

// --- Session-start end to end through sessionStartFromReader (kata sw2j) ---
// Every provider, OpenCode included, goes through buildStandardLaunchArgs:
// ParseSessionHook → walk-up → config dir → spawn gate.

// runSessionStart runs the unified SessionStart handler for providerName and
// returns what it wrote to the hook's stdout.
func runSessionStart(t *testing.T, providerName string, in []byte) string {
	t.Helper()
	orig := hookProviderName
	hookProviderName = providerName
	defer func() { hookProviderName = orig }()
	var out bytes.Buffer
	if err := sessionStartFromReader(bytes.NewReader(in), &out); err != nil {
		t.Fatalf("sessionStartFromReader must exit 0 (nil error), got: %v", err)
	}
	return out.String()
}

// setupOpencodeHookEnv points HOME at a temp dir and the OpenCode DB at dbPath
// (a missing file when ""), so no test ever reads the live OpenCode DB.
func setupOpencodeHookEnv(t *testing.T, dbPath string) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	if dbPath == "" {
		dbPath = filepath.Join(tmpHome, "missing-opencode.db")
	}
	t.Setenv(provider.OpenCodeDBEnv, dbPath)
}

func TestOpencodeHook_SessionStart_SubagentWithInlineParentIsRefused(t *testing.T) {
	setupOpencodeHookEnv(t, "")
	launches := captureSpawns(t)

	runSessionStart(t, provider.NameOpencode,
		[]byte(`{"session_id":"ses_child","cwd":"/work","parent_id":"ses_root"}`))
	if len(*launches) != 0 {
		t.Errorf("OpenCode subagent session must not spawn a daemon, got %+v", *launches)
	}
}

func TestOpencodeHook_SessionStart_ResumedSubagentRefusedViaDB(t *testing.T) {
	const root, child = "ses_root_resume", "ses_child_resume"
	b := opencodetest.NewDB(t)
	b.AddSessionWithDir(root, "", "/work/root")
	b.AddSessionWithDir(child, root, "/work/child")
	setupOpencodeHookEnv(t, b.Path())
	launches := captureSpawns(t)

	// Reconcile events carry no cwd or parent; the parent comes from the DB.
	runSessionStart(t, provider.NameOpencode, []byte(`{"session_id":"`+child+`","cwd":""}`))
	if len(*launches) != 0 {
		t.Errorf("resumed OpenCode subagent must not spawn a daemon, got %+v", *launches)
	}
}

func TestOpencodeHook_SessionStart_ResumedRootGetsCWDFromDB(t *testing.T) {
	const root = "ses_root_cwd"
	b := opencodetest.NewDB(t)
	b.AddSessionWithDir(root, "", "/work/from-db")
	setupOpencodeHookEnv(t, b.Path())
	launches := captureSpawns(t)

	runSessionStart(t, provider.NameOpencode, []byte(`{"session_id":"`+root+`","cwd":""}`))
	if len(*launches) != 1 {
		t.Fatalf("resumed OpenCode root must spawn one daemon, got %d", len(*launches))
	}
	got := (*launches)[0]
	if got.CWD != "/work/from-db" || got.TranscriptPath != "" || got.Provider != provider.NameOpencode {
		t.Errorf("launch = %+v, want provider opencode, cwd /work/from-db and no transcript_path", got)
	}
}

// TestOpencodeHook_SessionStart_PayloadParentPIDReachesLaunch: a payload-
// supplied parent PID flows through the standard builder into the launch
// (it used to survive only via the OpenCode-only cmd bypass).
func TestOpencodeHook_SessionStart_PayloadParentPIDReachesLaunch(t *testing.T) {
	setupOpencodeHookEnv(t, "")
	launches := captureSpawns(t)

	runSessionStart(t, provider.NameOpencode,
		[]byte(`{"session_id":"ses_pid","cwd":"/work","parent_pid":424242}`))
	if len(*launches) != 1 {
		t.Fatalf("OpenCode root must spawn one daemon, got %d", len(*launches))
	}
	if got := (*launches)[0].ParentPID; got != 424242 {
		t.Errorf("launch ParentPID = %d, want the payload's 424242", got)
	}
}

// TestClaudeHook_SessionStart_MissingTranscriptPathNoSpawn: the "transcript
// path required" rule is a parse-time postcondition now, not a cmd check.
func TestClaudeHook_SessionStart_MissingTranscriptPathNoSpawn(t *testing.T) {
	setupSyncTestEnv(t)
	launches := captureSpawns(t)

	runSessionStart(t, provider.NameClaudeCode, []byte(`{"session_id":"claude-missing-path","cwd":"/work"}`))
	if len(*launches) != 0 {
		t.Errorf("Claude SessionStart without transcript_path must not spawn, got %+v", *launches)
	}
}

// TestSessionStartHookStdoutIsUnchanged pins each provider's hook stdout on
// the success and the parse-error path: Claude and Codex write their JSON
// response, Cursor writes {}, OpenCode writes nothing.
func TestSessionStartHookStdoutIsUnchanged(t *testing.T) {
	const claudeOut = `{"continue":true,"stopReason":"","suppressOutput":false}` + "\n"
	const codexOut = `{"continue":true}` + "\n"
	const cursorOut = "{}\n"

	cases := []struct {
		name, provider string
		setup          func(t *testing.T) []byte // returns a valid payload
		want           string
	}{
		{"claude", provider.NameClaudeCode, func(t *testing.T) []byte {
			tmpDir := setupSyncTestEnv(t)
			b, _ := json.Marshal(map[string]string{"session_id": "claude-stdout", "transcript_path": testTranscriptPath(tmpDir), "cwd": tmpDir})
			return b
		}, claudeOut},
		{"codex", provider.NameCodex, func(t *testing.T) []byte {
			fixture, _ := setupCodexHookEnv(t)
			root := fixture.AddRoot("root-stdout")
			return codexHookInputJSON(t, root.ThreadUUID(), root.Path())
		}, codexOut},
		{"cursor", provider.NameCursor, func(t *testing.T) []byte {
			setupCursorHookEnv(t, "cursor-stdout")
			return cursorSessionStartJSON(t, "cursor-stdout", "/Users/jackie/dev/confab")
		}, cursorOut},
		{"opencode", provider.NameOpencode, func(t *testing.T) []byte {
			setupOpencodeHookEnv(t, "")
			return []byte(`{"session_id":"ses_stdout","cwd":"/work"}`)
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/success", func(t *testing.T) {
			payload := tc.setup(t)
			launches := captureSpawns(t)
			if got := runSessionStart(t, tc.provider, payload); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
			if len(*launches) != 1 {
				t.Errorf("valid %s payload must spawn one daemon, got %d", tc.name, len(*launches))
			}
		})
		t.Run(tc.name+"/parse-error", func(t *testing.T) {
			tc.setup(t)
			launches := captureSpawns(t)
			if got := runSessionStart(t, tc.provider, []byte("not json")); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
			if len(*launches) != 0 {
				t.Errorf("malformed %s payload must not spawn, got %d", tc.name, len(*launches))
			}
		})
	}
}
