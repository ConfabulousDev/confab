package provider

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/opencodetest"
	"github.com/ConfabulousDev/confab/pkg/types"
)

func TestOpencodeName(t *testing.T) {
	if got := (Opencode{}).Name(); got != NameOpencode {
		t.Errorf("Name() = %q, want %q", got, NameOpencode)
	}
}

func TestOpencodeSupportsCommitLinking(t *testing.T) {
	if (Opencode{}).SupportsCommitLinking() {
		t.Error("SupportsCommitLinking() = true, want false")
	}
}

func TestOpencodeWalkUpToRoot(t *testing.T) {
	id, path, err := (Opencode{}).WalkUpToRoot("test-session")
	if err != nil {
		t.Fatalf("WalkUpToRoot: %v", err)
	}
	if id != "test-session" {
		t.Errorf("session = %q, want %q", id, "test-session")
	}
	if path != "" {
		t.Errorf("path = %q, want \"\"", path)
	}
}

func TestOpencodeDefaultCWD(t *testing.T) {
	got := (Opencode{}).DefaultCWD("/home/user/.config/opencode/sessions/session-id.jsonl")
	want := "/home/user/.config/opencode/sessions"
	if got != want {
		t.Errorf("DefaultCWD() = %q, want %q", got, want)
	}
}

func TestOpencodeReadSessionHookInput_Valid(t *testing.T) {
	input := `{"session_id":"test-0199","cwd":"/work"}`
	p := Opencode{}
	got, err := p.ReadSessionHookInput(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ReadSessionHookInput: %v", err)
	}
	if got.SessionID != "test-0199" {
		t.Errorf("SessionID = %q, want %q", got.SessionID, "test-0199")
	}
	if got.CWD != "/work" {
		t.Errorf("CWD = %q, want %q", got.CWD, "/work")
	}
}

func TestOpencodeReadSessionHookInput_MissingSessionID(t *testing.T) {
	input := `{"cwd":"/work"}`
	_, err := (Opencode{}).ReadSessionHookInput(strings.NewReader(input))
	if err == nil {
		t.Fatal("expected error for missing session_id")
	}
	if !strings.Contains(err.Error(), "session_id") {
		t.Errorf("error = %q, want session_id error", err)
	}
}

func TestOpencodeReadSessionHookInput_InvalidJSON(t *testing.T) {
	_, err := (Opencode{}).ReadSessionHookInput(strings.NewReader("not-json"))
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestOpencodeReadSessionHookInput_InvalidSessionID(t *testing.T) {
	input := `{"session_id":"../../evil","cwd":"/work"}`
	_, err := (Opencode{}).ReadSessionHookInput(strings.NewReader(input))
	if err == nil {
		t.Fatal("expected error for invalid session_id (path traversal)")
	}
}

func TestOpencodeReadSessionHookInput_SetsParentPID(t *testing.T) {
	input := `{"session_id":"test-0199","cwd":"/work","parent_pid":4242}`
	got, err := (Opencode{}).ReadSessionHookInput(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ReadSessionHookInput: %v", err)
	}
	if got.ParentPID != 4242 {
		t.Errorf("ParentPID = %d, want 4242", got.ParentPID)
	}
}

// --- ParseSessionHook (the OpenCode session-start enrichment) ---------------

// parseOpencodeHook runs Opencode.ParseSessionHook on payload with logging
// captured, returning the result and the log contents.
func parseOpencodeHook(t *testing.T, payload string) (SessionStart, string, error) {
	t.Helper()
	logDir := logger.SetupForTesting(t)
	got, err := (Opencode{}).ParseSessionHook(strings.NewReader(payload))
	logBytes, _ := os.ReadFile(filepath.Join(logDir, "confab.log"))
	return got, string(logBytes), err
}

func TestOpencodeParseSessionHookRejectsInvalidInput(t *testing.T) {
	for name, payload := range map[string]string{
		"missing session_id": `{"cwd":"/work"}`,
		"invalid JSON":       `not-json`,
		"empty input":        ``,
		"path traversal id":  `{"session_id":"../../evil","cwd":"/work"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := (Opencode{}).ParseSessionHook(strings.NewReader(payload)); err == nil {
				t.Fatalf("ParseSessionHook must reject %s, got %+v", name, got)
			}
		})
	}
}

// TestOpencodeParseSessionHookUsesInlineFieldsWithoutDB is the fast path:
// session.created carries cwd, parent_id and parent_pid inline, so no SQLite
// lookup runs. The DB env points at a missing file; touching it would log a
// resolve-failure Warn.
func TestOpencodeParseSessionHookUsesInlineFieldsWithoutDB(t *testing.T) {
	t.Setenv(OpenCodeDBEnv, filepath.Join(t.TempDir(), "should-not-be-read.db"))

	got, logOut, err := parseOpencodeHook(t,
		`{"session_id":"ses_inline","cwd":"/work/inline","parent_pid":42,"parent_id":"ses_parent"}`)
	if err != nil {
		t.Fatalf("ParseSessionHook: %v", err)
	}
	want := SessionStart{ExternalID: "ses_inline", CWD: "/work/inline", ParentPID: 42, SessionParentID: "ses_parent"}
	if got != want {
		t.Errorf("ParseSessionHook() = %+v, want %+v (TranscriptPath stays empty for OpenCode)", got, want)
	}
	if strings.Contains(logOut, "Failed to resolve OpenCode session info") {
		t.Errorf("inline cwd must not trigger a DB lookup; log: %s", logOut)
	}
}

// TestOpencodeParseSessionHookResolvesCWDFromDB is the resume path: reconcile
// events send cwd "", so ParseSessionHook reads directory from the SQLite DB.
// The payload's parent_pid still flows through.
func TestOpencodeParseSessionHookResolvesCWDFromDB(t *testing.T) {
	const sid = "ses_resume_lookup"
	b := opencodetest.NewDB(t)
	b.AddSessionWithDir(sid, "", "/work/resumed")
	t.Setenv(OpenCodeDBEnv, b.Path())

	got, _, err := parseOpencodeHook(t, `{"session_id":"`+sid+`","cwd":"","parent_pid":99}`)
	if err != nil {
		t.Fatalf("ParseSessionHook: %v", err)
	}
	want := SessionStart{ExternalID: sid, CWD: "/work/resumed", ParentPID: 99}
	if got != want {
		t.Errorf("ParseSessionHook() = %+v, want %+v (cwd resolved from DB, root has no parent)", got, want)
	}
}

// TestOpencodeParseSessionHookResolvesParentIDFromDB: a resumed subagent's
// parent comes from the DB, so the spawn gate can refuse it.
func TestOpencodeParseSessionHookResolvesParentIDFromDB(t *testing.T) {
	const root, child = "ses_root_for_resume", "ses_child_for_resume"
	b := opencodetest.NewDB(t)
	b.AddSessionWithDir(root, "", "/work/parent")
	b.AddSessionWithDir(child, root, "/work/child")
	t.Setenv(OpenCodeDBEnv, b.Path())

	got, _, err := parseOpencodeHook(t, `{"session_id":"`+child+`","cwd":""}`)
	if err != nil {
		t.Fatalf("ParseSessionHook: %v", err)
	}
	if got.SessionParentID != root || got.CWD != "/work/child" {
		t.Errorf("ParseSessionHook() = %+v, want SessionParentID %q and CWD /work/child (from DB)", got, root)
	}
}

// TestOpencodeParseSessionHookDBErrorFallsBackToDefaults: an unreachable DB is
// never a parse error. The lookup failure is a Warn and the defaults (empty
// cwd, root) stand, so the spawn is not blocked.
func TestOpencodeParseSessionHookDBErrorFallsBackToDefaults(t *testing.T) {
	t.Setenv(OpenCodeDBEnv, filepath.Join(t.TempDir(), "nonexistent.db"))

	got, logOut, err := parseOpencodeHook(t, `{"session_id":"ses_nodb","cwd":""}`)
	if err != nil {
		t.Fatalf("ParseSessionHook returned error; resume must degrade gracefully: %v", err)
	}
	if want := (SessionStart{ExternalID: "ses_nodb"}); got != want {
		t.Errorf("ParseSessionHook() = %+v, want defaults %+v", got, want)
	}
	if !strings.Contains(logOut, "WARN") || !strings.Contains(logOut, "Failed to resolve OpenCode session info for ses_nodb") {
		t.Errorf("DB failure must log a resolve Warn; log: %s", logOut)
	}
}

// TestOpencodeParseSessionHookRowMissingKeepsDefaults: the DB exists but has
// no row yet; the result keeps empty defaults with no error.
func TestOpencodeParseSessionHookRowMissingKeepsDefaults(t *testing.T) {
	b := opencodetest.NewDB(t) // empty DB, no rows
	t.Setenv(OpenCodeDBEnv, b.Path())

	got, _, err := parseOpencodeHook(t, `{"session_id":"ses_absent","cwd":""}`)
	if err != nil {
		t.Fatalf("ParseSessionHook: %v", err)
	}
	if want := (SessionStart{ExternalID: "ses_absent"}); got != want {
		t.Errorf("ParseSessionHook() = %+v, want %+v (session not in DB)", got, want)
	}
}

// TestOpencodeParseSessionHookRowMissingPreservesInlineParent: the DB returns
// "" parent for a row not yet committed (sql.ErrNoRows). That must not clobber
// a plugin-supplied parent_id into root status, which would let the gate spawn
// a daemon for a subagent.
func TestOpencodeParseSessionHookRowMissingPreservesInlineParent(t *testing.T) {
	b := opencodetest.NewDB(t) // empty DB, no rows
	t.Setenv(OpenCodeDBEnv, b.Path())

	got, _, err := parseOpencodeHook(t, `{"session_id":"ses_child_uncommitted","cwd":"","parent_id":"ses_root"}`)
	if err != nil {
		t.Fatalf("ParseSessionHook: %v", err)
	}
	if got.SessionParentID != "ses_root" {
		t.Errorf("SessionParentID = %q, want inline %q preserved", got.SessionParentID, "ses_root")
	}
	if (Opencode{}).ShouldSpawnForInput(got) {
		t.Error("subagent with an inline parent must still be refused after an empty DB read")
	}
}

func TestOpencodeStateDir_Default(t *testing.T) {
	// Ensure env var is not set
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	got, err := (Opencode{}).StateDir()
	if err != nil {
		t.Fatalf("StateDir: %v", err)
	}
	want := filepath.Join(home, ".config", "opencode")
	if got != want {
		t.Errorf("StateDir() = %q, want %q", got, want)
	}
}

func TestOpencodeStateDir_WithEnv(t *testing.T) {
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", "/custom/opencode")
	got, err := (Opencode{}).StateDir()
	if err != nil {
		t.Fatalf("StateDir: %v", err)
	}
	if got != "/custom/opencode" {
		t.Errorf("StateDir() = %q, want %q", got, "/custom/opencode")
	}
}

func TestOpencodePluginDir(t *testing.T) {
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", "/custom/opencode")
	got, err := (Opencode{}).PluginDir()
	if err != nil {
		t.Fatalf("PluginDir: %v", err)
	}
	want := filepath.Join("/custom/opencode", "plugins")
	if got != want {
		t.Errorf("PluginDir() = %q, want %q", got, want)
	}
}

func TestOpencodeIsProcessPattern(t *testing.T) {
	tests := []struct {
		name    string
		cmd     string
		matches bool
	}{
		{"standalone opencode", "opencode", true},
		{"opencode CLI path", "/usr/local/bin/opencode", true},
		{"opencode with args", "opencode --version", true},
		{"mixed case", "OpenCode", true},
		{"electron opencode", "/opt/OpenCode/opencode", true},
		{"all uppercase", "OPENCODE", true},
		{"not opencode", "claude", false},
		{"not opencode 2", "codex", false},
		{"opencode as substring", "myopencodeapp", false},
		{"prefixed opencode", "preopencode", false},
		{"suffixed opencode", "opencodeextra", false},
		{"empty string", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := opencodeProcessPattern.MatchString(tt.cmd)
			if got != tt.matches {
				t.Errorf("opencodeProcessPattern.MatchString(%q) = %v, want %v", tt.cmd, got, tt.matches)
			}
		})
	}
}

func opencodePluginDir(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not determine test file path")
	}
	return filepath.Join(filepath.Dir(filename), "plugins")
}

func TestOpencodeInstallHooksWritesPlugin(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", tmpDir)

	p := Opencode{}
	gotPath, err := p.InstallHooks()
	if err != nil {
		t.Fatalf("InstallHooks() error = %v", err)
	}

	wantPath := filepath.Join(tmpDir, "plugins", "confab-sync.ts")
	if gotPath != wantPath {
		t.Errorf("InstallHooks() returned %q, want %q", gotPath, wantPath)
	}

	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("plugin file not written at %s: %v", wantPath, err)
	}

	source := string(data)
	if !strings.Contains(source, "ConfabSync") {
		t.Error("plugin file missing ConfabSync export")
	}
	if !strings.Contains(source, "session.created") {
		t.Error("plugin file missing session.created handler")
	}
	if !strings.Contains(source, "session-start --provider opencode") {
		t.Error("plugin file missing session-start command")
	}
	if !strings.Contains(source, "session-end --provider opencode") {
		t.Error("plugin file missing session-end command")
	}
}

func TestOpencodeUninstallHooksRemovesPlugin(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", tmpDir)

	p := Opencode{}
	if _, err := p.InstallHooks(); err != nil {
		t.Fatalf("InstallHooks() failed: %v", err)
	}

	gotPath, err := p.UninstallHooks()
	if err != nil {
		t.Fatalf("UninstallHooks() error = %v", err)
	}

	wantPath := filepath.Join(tmpDir, "plugins", "confab-sync.ts")
	if gotPath != wantPath {
		t.Errorf("UninstallHooks() returned %q, want %q", gotPath, wantPath)
	}

	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Errorf("plugin file still exists after UninstallHooks: %v", err)
	}
}

func TestOpencodeIsHooksInstalled(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", tmpDir)

	p := Opencode{}

	installed, err := p.IsHooksInstalled()
	if err != nil {
		t.Fatalf("IsHooksInstalled() before install: %v", err)
	}
	if installed {
		t.Error("IsHooksInstalled() = true before install, want false")
	}

	if _, err := p.InstallHooks(); err != nil {
		t.Fatalf("InstallHooks() failed: %v", err)
	}

	installed, err = p.IsHooksInstalled()
	if err != nil {
		t.Fatalf("IsHooksInstalled() after install: %v", err)
	}
	if !installed {
		t.Error("IsHooksInstalled() = false after install, want true")
	}

	if _, err := p.UninstallHooks(); err != nil {
		t.Fatalf("UninstallHooks() failed: %v", err)
	}

	installed, err = p.IsHooksInstalled()
	if err != nil {
		t.Fatalf("IsHooksInstalled() after uninstall: %v", err)
	}
	if installed {
		t.Error("IsHooksInstalled() = true after uninstall, want false")
	}
}

// TestOpencodeInstallHooksWritesEmbeddedPluginBytes pins that InstallHooks
// writes exactly the embedded plugin, and that the embedded plugin is exactly
// the canonical pkg/provider/plugins/confab-sync.ts.
func TestOpencodeInstallHooksWritesEmbeddedPluginBytes(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("CONFAB_OPENCODE_CONFIG_DIR", tmpDir)

	gotPath, err := Opencode{}.InstallHooks()
	if err != nil {
		t.Fatalf("InstallHooks() error = %v", err)
	}
	installed, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read installed plugin: %v", err)
	}
	canonical, err := os.ReadFile(filepath.Join(opencodePluginDir(t), "confab-sync.ts"))
	if err != nil {
		t.Fatalf("read canonical plugin source: %v", err)
	}
	if string(installed) != opencodePluginSource {
		t.Error("installed plugin bytes differ from the embedded opencodePluginSource")
	}
	if string(installed) != string(canonical) {
		t.Error("installed plugin bytes differ from pkg/provider/plugins/confab-sync.ts")
	}
}

// TestOpencodeHookInputJSON ensures the JSON round-trips correctly.
func TestOpencodeHookInputJSON(t *testing.T) {
	orig := types.OpenCodeHookInput{
		SessionID: "test-session",
		CWD:       "/work",
		ParentPID: 1234,
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got types.OpenCodeHookInput
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.SessionID != orig.SessionID {
		t.Errorf("SessionID = %q, want %q", got.SessionID, orig.SessionID)
	}
	if got.CWD != orig.CWD {
		t.Errorf("CWD = %q, want %q", got.CWD, orig.CWD)
	}
	if got.ParentPID != orig.ParentPID {
		t.Errorf("ParentPID = %d, want %d", got.ParentPID, orig.ParentPID)
	}
}

// TestOpencodePluginSourceDropsServerURL pins that the embedded plugin no
// longer references serverUrl. vitest covers the plugin's behavior, but it
// doesn't run under go test everywhere; this guard is cheap.
func TestOpencodePluginSourceDropsServerURL(t *testing.T) {
	if strings.Contains(opencodePluginSource, "serverUrl") {
		t.Error("bundled plugin source still references serverUrl")
	}
	if strings.Contains(opencodePluginSource, "server_url") {
		t.Error("bundled plugin source still emits server_url field")
	}
}

func TestOpencodePluginVitest(t *testing.T) {
	npmPath, err := exec.LookPath("npm")
	if err != nil {
		t.Fatal("npm not found on PATH; install Node.js (https://nodejs.org) to run TypeScript plugin tests")
	}

	pluginDir := opencodePluginDir(t)

	// Run the locally installed vitest via the package.json "test" script.
	// We never fetch packages on the fly — dependencies must be installed
	// beforehand (`npm ci` in pluginDir; CI does this). The test fails loudly
	// if they are missing rather than reaching out to the network.
	cmd := exec.Command(npmPath, "test")
	cmd.Dir = pluginDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vitest failed (run `npm ci` in %s if dependencies are missing):\n%s", pluginDir, string(out))
	}
}

func TestOpencodePluginTypeScript(t *testing.T) {
	npmPath, err := exec.LookPath("npm")
	if err != nil {
		t.Fatal("npm not found on PATH; install Node.js (https://nodejs.org) to validate the TypeScript plugin")
	}

	pluginDir := opencodePluginDir(t)

	// Type-check with the locally installed typescript via the package.json
	// "typecheck" script (tsc --noEmit). tsconfig.json selects the files to
	// check. As with the vitest test, dependencies must be pre-installed; we
	// never install on the fly.
	cmd := exec.Command(npmPath, "run", "typecheck")
	cmd.Dir = pluginDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("TypeScript type check failed (run `npm ci` in %s if dependencies are missing):\n%s", pluginDir, string(out))
	}
}

// CF-549 OnAlreadyRunning tests --------------------------------------------

// TestOpencodeOnAlreadyRunningLogsWarn asserts the OpenCode provider logs
// a Warn-level message when invoked. The text mentions multi-process
// resume so operators reading logs can identify the scenario.
func TestOpencodeOnAlreadyRunningLogsWarn(t *testing.T) {
	logDir := logger.SetupForTesting(t)

	Opencode{}.OnAlreadyRunning("ses_resume_collision")

	logBytes, err := os.ReadFile(filepath.Join(logDir, "confab.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	logOut := string(logBytes)
	if !strings.Contains(logOut, "ses_resume_collision") {
		t.Errorf("log missing externalID; got: %s", logOut)
	}
	if !strings.Contains(logOut, "WARN") {
		t.Errorf("log missing WARN level; got: %s", logOut)
	}
	if !strings.Contains(logOut, "multi-process resume") {
		t.Errorf("log missing diagnostic phrase \"multi-process resume\"; got: %s", logOut)
	}
}

// TestClaudeOnAlreadyRunningSilent asserts ClaudeCode.OnAlreadyRunning is
// a no-op (does not write to the log). Claude fires SessionStart on every
// turn, so hook deduplication is the normal path — logging would be noise.
func TestClaudeOnAlreadyRunningSilent(t *testing.T) {
	logDir := logger.SetupForTesting(t)

	ClaudeCode{}.OnAlreadyRunning("ses_anything")

	logBytes, _ := os.ReadFile(filepath.Join(logDir, "confab.log"))
	if strings.Contains(string(logBytes), "ses_anything") {
		t.Errorf("ClaudeCode.OnAlreadyRunning should not log; got: %s", string(logBytes))
	}
}

// TestCodexOnAlreadyRunningSilent asserts Codex.OnAlreadyRunning is a
// no-op. Codex fires SessionStart for every subagent; the already-running
// hit is normal hook dedup, not an error.
func TestCodexOnAlreadyRunningSilent(t *testing.T) {
	logDir := logger.SetupForTesting(t)

	Codex{}.OnAlreadyRunning("ses_anything_codex")

	logBytes, _ := os.ReadFile(filepath.Join(logDir, "confab.log"))
	if strings.Contains(string(logBytes), "ses_anything_codex") {
		t.Errorf("Codex.OnAlreadyRunning should not log; got: %s", string(logBytes))
	}
}
