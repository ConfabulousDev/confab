// ABOUTME: Tests for the provider-aware bundled skill installer.
// ABOUTME: Exercises stub/payload rendering, install, uninstall, backup, skip-identical, and failure safety.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var allSkillProviders = []string{SkillProviderClaude, SkillProviderCodex, SkillProviderOpencode, SkillProviderCursor}

func mustStub(t *testing.T, providerName, name string) string {
	t.Helper()
	stub, err := bundledSkillStub(providerName, name)
	if err != nil {
		t.Fatalf("bundledSkillStub(%q, %q): %v", providerName, name, err)
	}
	return stub
}

func mustPayload(t *testing.T, providerName, name string) string {
	t.Helper()
	payload, err := BundledSkillPayload(providerName, name)
	if err != nil {
		t.Fatalf("BundledSkillPayload(%q, %q): %v", providerName, name, err)
	}
	return payload
}

// TestRetroStubTellsAgentToRunSkillsShow: every provider's installed stub
// points the agent at `confab skills show retro --provider <p>` for its own
// provider, allows that command, and carries none of the full instructions.
func TestRetroStubTellsAgentToRunSkillsShow(t *testing.T) {
	for _, p := range allSkillProviders {
		t.Run(p, func(t *testing.T) {
			stub := mustStub(t, p, retroSkillName)
			for _, want := range []string{
				"---\nname: retro\n",
				"disable-model-invocation: true",
				"argument-hint: <session-id> [optional question or focus]",
				"allowed-tools: Bash(confab skills show *), Bash(confab retro *), Read, Glob",
				"confab skills show retro --provider " + p + "\n",
				"$ARGUMENTS",
			} {
				if !strings.Contains(stub, want) {
					t.Errorf("stub for %s must contain %q; got:\n%s", p, want, stub)
				}
			}
			for _, other := range allSkillProviders {
				if other != p && strings.Contains(stub, "--provider "+other+"\n") {
					t.Errorf("stub for %s must not name provider %s:\n%s", p, other, stub)
				}
			}
			if strings.Contains(stub, "confab retro --output-dir") {
				t.Errorf("stub for %s must not inline the payload instructions:\n%s", p, stub)
			}
		})
	}
}

// TestRetroPayloadRendersPerProvider: the payload is the instructions body
// (no frontmatter), and the local raw transcript hint is provider-specific:
// Codex points at its rollouts, everyone else at the Claude projects glob.
func TestRetroPayloadRendersPerProvider(t *testing.T) {
	const claudeGlob = "Glob: ~/.claude/projects/**/<external_id>.jsonl"
	const codexGlob = "Glob: ~/.codex/sessions/**/rollout-*<external_id>.jsonl"
	tests := []struct {
		provider, wantGlob, wantNot, wantTail string
	}{
		{SkillProviderClaude, claudeGlob, codexGlob, "Read transcript.xml or the local raw\ntranscript if available."},
		{SkillProviderCodex, codexGlob, claudeGlob, "Read transcript.xml or the local raw\nrollout if available."},
		{SkillProviderOpencode, claudeGlob, codexGlob, "Read transcript.xml or the local raw\ntranscript if available."},
		{SkillProviderCursor, claudeGlob, codexGlob, "Read transcript.xml or the local raw\ntranscript if available."},
	}
	for _, tc := range tests {
		t.Run(tc.provider, func(t *testing.T) {
			payload := mustPayload(t, tc.provider, retroSkillName)
			if strings.HasPrefix(payload, "---") || strings.Contains(payload, "allowed-tools:") {
				t.Errorf("payload must not carry frontmatter:\n%s", payload)
			}
			for _, want := range []string{
				"The user wants to retrospect on a session",
				`confab retro --output-dir "$RETRO_DIR" <session-id>`,
				tc.wantGlob,
				tc.wantTail,
			} {
				if !strings.Contains(payload, want) {
					t.Errorf("payload for %s must contain %q; got:\n%s", tc.provider, want, payload)
				}
			}
			if strings.Contains(payload, tc.wantNot) {
				t.Errorf("payload for %s must not contain %q", tc.provider, tc.wantNot)
			}
		})
	}
}

func TestBundledSkillRenderersRejectUnknownSkill(t *testing.T) {
	if _, err := BundledSkillPayload(SkillProviderClaude, "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("BundledSkillPayload(unknown) error = %v, want an error naming the skill", err)
	}
	if _, err := bundledSkillStub(SkillProviderClaude, "nope"); err == nil {
		t.Error("bundledSkillStub(unknown) returned nil error")
	}
	if err := InstallBundledSkill(t.TempDir(), SkillProviderClaude, "nope"); err == nil {
		t.Error("InstallBundledSkill(unknown) returned nil error")
	}
}

// TestInstallBundledSkill_SkipsWriteWhenIdentical: re-installing an
// up-to-date skill must not rewrite it (no mtime churn) and must not create
// a backup.
func TestInstallBundledSkill_SkipsWriteWhenIdentical(t *testing.T) {
	stateDir := t.TempDir()
	if err := InstallBundledSkill(stateDir, SkillProviderCodex, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}
	path := SkillPath(stateDir, retroSkillName)
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	if err := InstallBundledSkill(stateDir, SkillProviderCodex, retroSkillName); err != nil {
		t.Fatalf("second InstallBundledSkill() failed: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("identical skill must not be rewritten: mtime %v, want %v", info.ModTime(), old)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Errorf("identical skill must not be backed up (stat err = %v)", err)
	}
}

// TestInstallBundledSkill_RewritesForOtherProvider: the stub is rendered per
// provider, so a file holding another provider's stub counts as different.
func TestInstallBundledSkill_RewritesForOtherProvider(t *testing.T) {
	stateDir := t.TempDir()
	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}
	if err := InstallBundledSkill(stateDir, SkillProviderCodex, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}
	got, err := os.ReadFile(SkillPath(stateDir, retroSkillName))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := mustStub(t, SkillProviderCodex, retroSkillName); string(got) != want {
		t.Errorf("skill must hold the codex stub; got:\n%s", got)
	}
}

func TestInstallBundledSkill(t *testing.T) {
	stateDir := t.TempDir()

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Failed to read installed skill: %v", err)
	}

	if want := mustStub(t, SkillProviderClaude, retroSkillName); string(content) != want {
		t.Errorf("installed skill must be the rendered stub; got:\n%s\nwant:\n%s", content, want)
	}
}

func TestInstallBundledSkill_CreatesParentDirs(t *testing.T) {
	stateDir := t.TempDir()

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	dir := filepath.Dir(SkillPath(stateDir, retroSkillName))
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Parent dir doesn't exist: %v", err)
	}
	if !info.IsDir() {
		t.Error("Parent path is not a directory")
	}
}

func TestUninstallBundledSkill(t *testing.T) {
	stateDir := t.TempDir()

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	if err := UninstallBundledSkill(stateDir, retroSkillName); err != nil {
		t.Fatalf("UninstallBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("Skill file still exists after uninstall")
	}

	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("Skill directory still exists after uninstall")
	}
}

func TestUninstallBundledSkill_NotInstalled(t *testing.T) {
	stateDir := t.TempDir()

	if err := UninstallBundledSkill(stateDir, retroSkillName); err != nil {
		t.Fatalf("UninstallBundledSkill() failed on non-existent skill: %v", err)
	}
}

func TestIsBundledSkillInstalled(t *testing.T) {
	stateDir := t.TempDir()

	if IsBundledSkillInstalled(stateDir, retroSkillName) {
		t.Error("IsBundledSkillInstalled() = true before install")
	}

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	if !IsBundledSkillInstalled(stateDir, retroSkillName) {
		t.Error("IsBundledSkillInstalled() = false after install")
	}
}

func TestInstallBundledSkill_BackupOnUpdate(t *testing.T) {
	stateDir := t.TempDir()

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	oldContent := "user customized content"
	if err := os.WriteFile(path, []byte(oldContent), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	bakContent, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("Backup file not created: %v", err)
	}
	if string(bakContent) != oldContent {
		t.Errorf("Backup content = %q, want %q", string(bakContent), oldContent)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := mustStub(t, SkillProviderClaude, retroSkillName); string(got) != want {
		t.Errorf("customized skill must be replaced by the stub; got:\n%s", got)
	}

	// A further install finds the file current: the single backup keeps the
	// user's content rather than being overwritten with the stub.
	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}
	bakContent, err = os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("Backup file gone after re-install: %v", err)
	}
	if string(bakContent) != oldContent {
		t.Errorf("re-install clobbered the backup: got %q, want %q", string(bakContent), oldContent)
	}
}

// TestInstallBundledSkills_LeavesUserSkillsAlone verifies installing the
// bundle touches only shipped skills: the user's own skills survive, including
// one named "til" (confab used to prune a retired /til skill, which could
// delete a user's skill of that name).
func TestInstallBundledSkills_LeavesUserSkillsAlone(t *testing.T) {
	stateDir := t.TempDir()

	userSkills := map[string]string{"til": "user til skill", "my-custom": "user skill"}
	for name, content := range userSkills {
		path := SkillPath(stateDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := InstallBundledSkills(stateDir, SkillProviderClaude); err != nil {
		t.Fatalf("InstallBundledSkills() failed: %v", err)
	}

	if !IsBundledSkillInstalled(stateDir, retroSkillName) {
		t.Error("/retro skill not installed")
	}
	for name, content := range userSkills {
		if got, err := os.ReadFile(SkillPath(stateDir, name)); err != nil || string(got) != content {
			t.Errorf("user skill %q altered/removed: got %q err %v", name, string(got), err)
		}
	}
}

// TestInstallBundledSkills_Idempotent verifies installing the bundle twice is safe.
func TestInstallBundledSkills_Idempotent(t *testing.T) {
	stateDir := t.TempDir()

	if err := InstallBundledSkills(stateDir, SkillProviderClaude); err != nil {
		t.Fatalf("first InstallBundledSkills() failed: %v", err)
	}
	if err := InstallBundledSkills(stateDir, SkillProviderClaude); err != nil {
		t.Fatalf("second InstallBundledSkills() failed: %v", err)
	}

	if !IsBundledSkillInstalled(stateDir, retroSkillName) {
		t.Error("/retro skill not installed after reconcile")
	}
}

func TestInstallBundledSkill_FailsWhenBackupFails(t *testing.T) {
	stateDir := t.TempDir()

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("InstallBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	customContent := "user customized content"
	if err := os.WriteFile(path, []byte(customContent), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := os.Mkdir(path+".bak", 0o755); err != nil {
		t.Fatalf("Mkdir(bakPath) failed: %v", err)
	}

	if err := InstallBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err == nil {
		t.Fatal("InstallBundledSkill() returned nil, want error when backup write fails")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(path) failed: %v", err)
	}
	if string(got) != customContent {
		t.Errorf("Install overwrote the customized file even though backup failed: got %q, want %q",
			string(got), customContent)
	}
}
