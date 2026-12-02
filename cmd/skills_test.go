package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/pathcanon"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

func setupSkillsCommandEnv(t *testing.T) (tmpDir, claudeDir, codexDir, cursorDir string) {
	t.Helper()
	tmpDir = t.TempDir()
	claudeDir = filepath.Join(tmpDir, ".claude")
	codexDir = filepath.Join(tmpDir, ".codex")
	cursorDir = filepath.Join(tmpDir, ".cursor")
	t.Setenv("HOME", tmpDir)
	t.Setenv(provider.ClaudeStateDirEnv, claudeDir)
	t.Setenv(provider.CodexStateDirEnv, codexDir)
	t.Setenv(provider.CursorStateDirEnv, cursorDir)
	origProvider, origConfigDir := skillsProviderName, skillsShowConfigDir
	skillsProviderName, skillsShowConfigDir = "", ""
	t.Cleanup(func() { skillsProviderName, skillsShowConfigDir = origProvider, origConfigDir })
	return tmpDir, claudeDir, codexDir, cursorDir
}

// TestSkillsRemoveTargetsIncludesOpencode guards the m9mb bug fix:
// skillsRemoveTargets previously omitted opencode even though opencode
// installs the /retro skill, so `skills remove` left opencode skills behind.
func TestSkillsRemoveTargetsIncludesOpencode(t *testing.T) {
	origProvider := skillsProviderName
	skillsProviderName = ""
	t.Cleanup(func() { skillsProviderName = origProvider })

	targets, err := skillsRemoveTargets()
	if err != nil {
		t.Fatalf("skillsRemoveTargets: %v", err)
	}
	got := make(map[string]bool)
	for _, p := range targets {
		got[p.Name()] = true
	}
	for _, want := range []string{
		provider.NameClaudeCode,
		provider.NameCodex,
		provider.NameCursor,
		provider.NameOpencode,
	} {
		if !got[want] {
			t.Errorf("skillsRemoveTargets missing %q; got %v", want, got)
		}
	}
}

func TestSkillsAddInstallsForAllDetectedProviders(t *testing.T) {
	_, claudeDir, codexDir, _ := setupSkillsCommandEnv(t)
	stubProviderDetect(t, "claude", "codex")

	if err := skillsAddCmd.RunE(skillsAddCmd, nil); err != nil {
		t.Fatalf("skills add: %v", err)
	}

	for _, base := range []string{claudeDir, codexDir} {
		for _, skill := range []string{"retro"} {
			path := filepath.Join(base, "skills", skill, "SKILL.md")
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("expected %s after skills add: %v", path, err)
			}
		}
	}
}

func TestSkillsRemoveRemovesFromAllProviderDirs(t *testing.T) {
	_, claudeDir, codexDir, cursorDir := setupSkillsCommandEnv(t)
	stubProviderDetect(t, "claude")

	for _, base := range []string{claudeDir, codexDir, cursorDir} {
		for _, skill := range []string{"retro"} {
			path := filepath.Join(base, "skills", skill, "SKILL.md")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", path, err)
			}
			if err := os.WriteFile(path, []byte("custom"), 0o644); err != nil {
				t.Fatalf("write %s: %v", path, err)
			}
		}
	}

	if err := skillsRemoveCmd.RunE(skillsRemoveCmd, nil); err != nil {
		t.Fatalf("skills remove: %v", err)
	}

	for _, base := range []string{claudeDir, codexDir, cursorDir} {
		for _, skill := range []string{"retro"} {
			path := filepath.Join(base, "skills", skill)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be removed, stat err=%v", path, err)
			}
		}
	}
}

// runSkillsShow runs `confab skills show <args>` with --provider set to
// providerName and returns what it printed to stdout.
func runSkillsShow(t *testing.T, providerName string, args ...string) (string, error) {
	t.Helper()
	return runSkillsShowWithDir(t, providerName, "", args...)
}

// runSkillsShowWithDir is runSkillsShow with --config-dir set to configDir.
func runSkillsShowWithDir(t *testing.T, providerName, configDir string, args ...string) (string, error) {
	t.Helper()
	origProvider, origConfigDir := skillsProviderName, skillsShowConfigDir
	skillsProviderName, skillsShowConfigDir = providerName, configDir
	t.Cleanup(func() { skillsProviderName, skillsShowConfigDir = origProvider, origConfigDir })
	var out bytes.Buffer
	skillsShowCmd.SetOut(&out)
	t.Cleanup(func() { skillsShowCmd.SetOut(nil) })
	err := skillsShowCmd.RunE(skillsShowCmd, args)
	return out.String(), err
}

func TestSkillsShowPrintsProviderPayload(t *testing.T) {
	setupSkillsCommandEnv(t)
	for _, p := range []string{provider.NameClaudeCode, provider.NameCodex, provider.NameOpencode, provider.NameCursor} {
		t.Run(p, func(t *testing.T) {
			got, err := runSkillsShow(t, p, "retro")
			if err != nil {
				t.Fatalf("skills show retro --provider %s: %v", p, err)
			}
			prov, err := provider.Get(p)
			if err != nil {
				t.Fatal(err)
			}
			stateDir, err := prov.StateDir()
			if err != nil {
				t.Fatal(err)
			}
			want, err := config.BundledSkillPayload(p, "", stateDir, "retro")
			if err != nil {
				t.Fatalf("BundledSkillPayload: %v", err)
			}
			if got != want {
				t.Errorf("skills show printed:\n%s\nwant the %s payload:\n%s", got, p, want)
			}
		})
	}
}

// TestSkillsShowCodexGlobHonoursCodexDir (kata jvwq): the Codex rollout glob
// is rooted at the Codex state dir, so CONFAB_CODEX_DIR moves it.
func TestSkillsShowCodexGlobHonoursCodexDir(t *testing.T) {
	_, _, codexDir, _ := setupSkillsCommandEnv(t)
	got, err := runSkillsShow(t, provider.NameCodex, "retro")
	if err != nil {
		t.Fatalf("skills show: %v", err)
	}
	want := "Glob: " + filepath.Join(pathcanon.CanonicalDir(codexDir), "sessions", "**", "rollout-*<external_id>.jsonl")
	if !strings.Contains(got, want) {
		t.Errorf("codex payload must contain %q; got:\n%s", want, got)
	}
}

// TestSkillsShowClaudeGlobHonoursClaudeDir: without --config-dir, the Claude
// glob is rooted at the Claude state dir (CONFAB_CLAUDE_DIR-aware).
func TestSkillsShowClaudeGlobHonoursClaudeDir(t *testing.T) {
	_, claudeDir, _, _ := setupSkillsCommandEnv(t)
	got, err := runSkillsShow(t, provider.NameClaudeCode, "retro")
	if err != nil {
		t.Fatalf("skills show: %v", err)
	}
	want := "Glob: " + filepath.Join(pathcanon.CanonicalDir(claudeDir), "projects", "**", "<external_id>.jsonl")
	if !strings.Contains(got, want) {
		t.Errorf("claude payload must contain %q; got:\n%s", want, got)
	}
}

func TestSkillsShowRequiresProvider(t *testing.T) {
	out, err := runSkillsShow(t, "", "retro")
	if err == nil || !strings.Contains(err.Error(), `"provider"`) {
		t.Fatalf("skills show without --provider: err = %v, want a required-flag error", err)
	}
	if out != "" {
		t.Errorf("nothing must be printed on error; got %q", out)
	}
}

func TestSkillsShowRejectsUnknownProvider(t *testing.T) {
	if _, err := runSkillsShow(t, "vim", "retro"); err == nil {
		t.Fatal("skills show --provider vim: want error")
	}
}

func TestSkillsShowRejectsUnknownSkillListingKnownOnes(t *testing.T) {
	out, err := runSkillsShow(t, provider.NameCodex, "til")
	if err == nil || !strings.Contains(err.Error(), "til") || !strings.Contains(err.Error(), "retro") {
		t.Fatalf("skills show til: err = %v, want an error naming the skill and listing retro", err)
	}
	if out != "" {
		t.Errorf("nothing must be printed on error; got %q", out)
	}
}

func TestSkillsShowIsListedInHelpWithOneArg(t *testing.T) {
	if skillsShowCmd.Hidden {
		t.Error("skills show must be visible in help")
	}
	if err := skillsShowCmd.Args(skillsShowCmd, nil); err == nil {
		t.Error("skills show with no skill name must be rejected")
	}
	if err := skillsShowCmd.Args(skillsShowCmd, []string{"retro", "extra"}); err == nil {
		t.Error("skills show with two names must be rejected")
	}
	found := false
	for _, c := range skillsCmd.Commands() {
		if c == skillsShowCmd {
			found = true
		}
	}
	if !found {
		t.Error("show must be registered under confab skills")
	}
}

// TestSkillsShowPassesConfigDirIntoPayload (kata jpdh): --config-dir is
// rendered into the payload's `confab retro` and `confab session download`
// commands, single-quoted, as the canonical binding key, and roots the local
// raw glob (kata jvwq).
func TestSkillsShowPassesConfigDirIntoPayload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := runSkillsShowWithDir(t, provider.NameClaudeCode, dir, "retro")
	if err != nil {
		t.Fatalf("skills show --config-dir: %v", err)
	}
	canon := pathcanon.CanonicalDir(dir)
	for _, want := range []string{
		"confab retro --provider claude-code --config-dir '" + canon + "' <session-id>",
		"confab session download --provider claude-code --config-dir '" + canon + "' --output-dir",
		"Glob: " + filepath.Join(canon, "projects", "**", "<external_id>.jsonl"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("payload must contain %q; got:\n%s", want, got)
		}
	}
}

// TestSkillsShowRejectsConfigDirForNonClaude: a custom config dir is
// claude-code only (the provider.GetWithDir rule), so the other providers
// error and print nothing.
func TestSkillsShowRejectsConfigDirForNonClaude(t *testing.T) {
	for _, p := range []string{provider.NameCodex, provider.NameOpencode, provider.NameCursor} {
		t.Run(p, func(t *testing.T) {
			out, err := runSkillsShowWithDir(t, p, t.TempDir(), "retro")
			if err == nil || !strings.Contains(err.Error(), "config-dir") {
				t.Fatalf("skills show --provider %s --config-dir: err = %v, want a --config-dir error", p, err)
			}
			if out != "" {
				t.Errorf("nothing must be printed on error; got %q", out)
			}
		})
	}
}
