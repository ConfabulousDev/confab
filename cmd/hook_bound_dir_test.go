// ABOUTME: Tests that Claude hooks fired from a bound --config-dir outside
// ABOUTME: ~/.claude and CONFAB_CLAUDE_DIR reach that dir's binding (kata 1bam).
package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/pathcanon"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// outsideClaudeDir returns a fresh custom Claude config dir that is neither
// under HOME/.claude nor under CONFAB_CLAUDE_DIR (setupSkillHookEnv sets both
// to HOME/.claude).
func outsideClaudeDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "custom-claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	return dir
}

// captureSpawns replaces the stubbed spawner with one that records every
// launch the hook asks for.
func captureSpawns(t *testing.T) *[]daemonLaunchInput {
	t.Helper()
	var launches []daemonLaunchInput
	orig := spawnDaemonFunc
	spawnDaemonFunc = func(in *daemonLaunchInput) error {
		launches = append(launches, *in)
		return nil
	}
	t.Cleanup(func() { spawnDaemonFunc = orig })
	return &launches
}

// TestClaudeSessionStart_BoundDirOutsideClaudeHome_SpawnsWithBinding: a
// SessionStart whose transcript lives under a bound custom dir C1 outside
// ~/.claude and CONFAB_CLAUDE_DIR is accepted: the daemon launch carries C1 as
// its config dir and the skill stub is refreshed in C1, not the default dir.
func TestClaudeSessionStart_BoundDirOutsideClaudeHome_SpawnsWithBinding(t *testing.T) {
	claudeDir, _ := setupSkillHookEnv(t)
	launches := captureSpawns(t)
	customDir := outsideClaudeDir(t)
	writeClaudeBinding(t, customDir)

	runSessionStartAs(t, provider.NameClaudeCode, claudeSessionInput(t, customDir))

	if len(*launches) != 1 {
		t.Fatalf("SessionStart from a bound dir must spawn one daemon, got %d launches", len(*launches))
	}
	got := (*launches)[0]
	if want := pathcanon.CanonicalDir(customDir); got.ConfigDir != want {
		t.Errorf("daemon launch config dir = %q, want the bound dir %q", got.ConfigDir, want)
	}
	if got.ExternalID != skillHookSessionID {
		t.Errorf("daemon launch session id = %q, want %q", got.ExternalID, skillHookSessionID)
	}
	assertSkillIsStub(t, customDir, provider.NameClaudeCode)
	assertNoSkill(t, claudeDir)
}

// TestClaudeSessionStart_UnboundDirOutsideClaudeHome_Rejected: an unbound
// custom dir outside the allowed roots is still rejected; no daemon starts.
func TestClaudeSessionStart_UnboundDirOutsideClaudeHome_Rejected(t *testing.T) {
	setupSkillHookEnv(t)
	launches := captureSpawns(t)
	customDir := outsideClaudeDir(t)
	// A binding for a different dir makes the hook take the bindings path.
	writeClaudeBinding(t, outsideClaudeDir(t))

	runSessionStartAs(t, provider.NameClaudeCode, claudeSessionInput(t, customDir))

	if len(*launches) != 0 {
		t.Errorf("SessionStart from an unbound custom dir must not spawn a daemon, got %+v", *launches)
	}
	assertNoSkill(t, customDir)
}

// TestUploadConfigForHook_BoundDirOutsideClaudeHome: a tool-use hook from a
// bound dir outside ~/.claude resolves that dir's backend, not the default.
func TestUploadConfigForHook_BoundDirOutsideClaudeHome(t *testing.T) {
	setupSkillHookEnv(t)
	customDir := outsideClaudeDir(t)
	writeClaudeBinding(t, customDir)
	transcript := filepath.Join(customDir, "projects", "enc-cwd", skillHookSessionID+".jsonl")

	cfg, err := uploadConfigForHook(provider.ClaudeCode{}, transcript)
	if err != nil {
		t.Fatalf("uploadConfigForHook from a bound dir: %v", err)
	}
	if cfg.BackendURL != "https://b1.example" {
		t.Errorf("backend = %q, want the bound dir's https://b1.example", cfg.BackendURL)
	}
}

// TestClaudeUserPromptSubmit_BoundDirOutsideClaudeHome_SpawnsWithBinding
// (kata zeqq): UserPromptSubmit validates like SessionStart, so a transcript
// under a bound custom dir outside ~/.claude still spawns, carrying that dir.
func TestClaudeUserPromptSubmit_BoundDirOutsideClaudeHome_SpawnsWithBinding(t *testing.T) {
	setupSkillHookEnv(t)
	launches := captureSpawns(t)
	customDir := outsideClaudeDir(t)
	writeClaudeBinding(t, customDir)

	if err := handleUserPromptSubmit(bytes.NewReader(claudeSessionInput(t, customDir)), io.Discard); err != nil {
		t.Fatalf("user-prompt-submit: %v", err)
	}

	if len(*launches) != 1 {
		t.Fatalf("UserPromptSubmit from a bound dir must spawn one daemon, got %d launches", len(*launches))
	}
	if want := pathcanon.CanonicalDir(customDir); (*launches)[0].ConfigDir != want {
		t.Errorf("daemon launch config dir = %q, want the bound dir %q", (*launches)[0].ConfigDir, want)
	}
}

// TestClaudeUserPromptSubmit_UnboundDirOutsideClaudeHome_Rejected (kata
// zeqq): an unbound custom dir is rejected by UserPromptSubmit exactly as by
// SessionStart; before the fix UPS spawned a daemon for it anyway.
func TestClaudeUserPromptSubmit_UnboundDirOutsideClaudeHome_Rejected(t *testing.T) {
	setupSkillHookEnv(t)
	launches := captureSpawns(t)
	customDir := outsideClaudeDir(t)
	writeClaudeBinding(t, outsideClaudeDir(t))

	if err := handleUserPromptSubmit(bytes.NewReader(claudeSessionInput(t, customDir)), io.Discard); err != nil {
		t.Fatalf("user-prompt-submit: %v", err)
	}

	if len(*launches) != 0 {
		t.Errorf("UserPromptSubmit from an unbound custom dir must not spawn a daemon, got %+v", *launches)
	}
}

// TestClaudeUserPromptSubmit_UnboundDirNoBindings_Rejected (kata zeqq): with
// no bindings at all, an unbound custom dir must not spawn either; before the
// fix that daemon synced to the default backend.
func TestClaudeUserPromptSubmit_UnboundDirNoBindings_Rejected(t *testing.T) {
	setupSkillHookEnv(t)
	launches := captureSpawns(t)

	if err := handleUserPromptSubmit(bytes.NewReader(claudeSessionInput(t, outsideClaudeDir(t))), io.Discard); err != nil {
		t.Fatalf("user-prompt-submit: %v", err)
	}

	if len(*launches) != 0 {
		t.Errorf("UserPromptSubmit from an unbound custom dir must not spawn a daemon, got %+v", *launches)
	}
}
