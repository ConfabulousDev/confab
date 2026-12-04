package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
)

// skillStubPath is where the bundled /retro stub lands under a state dir.
func skillStubPath(stateDir string) string {
	return filepath.Join(stateDir, "skills", "retro", "SKILL.md")
}

func readSkillStub(t *testing.T, stateDir string) string {
	t.Helper()
	data, err := os.ReadFile(skillStubPath(stateDir))
	if err != nil {
		t.Fatalf("read skill stub: %v", err)
	}
	return string(data)
}

// TestInstallSkillsWritesTheConfigStubForEveryProvider pins that the package
// function writes exactly what config.InstallBundledSkills writes for the
// provider's skill-provider constant, so installed stub bytes don't change.
func TestInstallSkillsWritesTheConfigStubForEveryProvider(t *testing.T) {
	cases := []struct {
		p             Provider
		env           string
		skillProvider string
	}{
		{ClaudeCode{}, ClaudeStateDirEnv, config.SkillProviderClaude},
		{Codex{}, CodexStateDirEnv, config.SkillProviderCodex},
		{Opencode{}, "CONFAB_OPENCODE_CONFIG_DIR", config.SkillProviderOpencode},
		{Cursor{}, CursorStateDirEnv, config.SkillProviderCursor},
	}
	for _, tc := range cases {
		t.Run(tc.p.Name(), func(t *testing.T) {
			stateDir := t.TempDir()
			t.Setenv(tc.env, stateDir)

			if err := InstallSkills(tc.p); err != nil {
				t.Fatalf("InstallSkills(%s) error = %v", tc.p.Name(), err)
			}
			got := readSkillStub(t, stateDir)

			if err := os.RemoveAll(filepath.Join(stateDir, "skills")); err != nil {
				t.Fatalf("RemoveAll: %v", err)
			}
			if err := config.InstallBundledSkills(stateDir, tc.skillProvider); err != nil {
				t.Fatalf("config.InstallBundledSkills error = %v", err)
			}
			if want := readSkillStub(t, stateDir); got != want {
				t.Errorf("InstallSkills(%s) stub differs from config.InstallBundledSkills(%q):\ngot:\n%s\nwant:\n%s", tc.p.Name(), tc.skillProvider, got, want)
			}
		})
	}
}

func TestInstallSkillsHonorsClaudeConfigDirOverride(t *testing.T) {
	t.Setenv(ClaudeStateDirEnv, t.TempDir())
	override := t.TempDir()
	p, err := GetWithDir(NameClaudeCode, override)
	if err != nil {
		t.Fatalf("GetWithDir: %v", err)
	}

	if err := InstallSkills(p); err != nil {
		t.Fatalf("InstallSkills error = %v", err)
	}
	got := readSkillStub(t, override)
	if !strings.Contains(got, override) {
		t.Errorf("stub under the override dir does not bake --config-dir %s:\n%s", override, got)
	}

	if err := os.RemoveAll(filepath.Join(override, "skills")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := config.InstallBundledSkills(override, config.SkillProviderClaude); err != nil {
		t.Fatalf("config.InstallBundledSkills error = %v", err)
	}
	if want := readSkillStub(t, override); got != want {
		t.Errorf("override stub differs from config.InstallBundledSkills:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestIsSkillInstalledAndUninstallSkills(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, stateDir)
	p := Codex{}

	if IsSkillInstalled(p, "retro") {
		t.Fatal("IsSkillInstalled = true before install, want false")
	}
	if err := InstallSkills(p); err != nil {
		t.Fatalf("InstallSkills error = %v", err)
	}
	if !IsSkillInstalled(p, "retro") {
		t.Fatal("IsSkillInstalled = false after install, want true")
	}
	if IsSkillInstalled(p, "no-such-skill") {
		t.Error("IsSkillInstalled(no-such-skill) = true, want false")
	}
	if err := UninstallSkills(p); err != nil {
		t.Fatalf("UninstallSkills error = %v", err)
	}
	if IsSkillInstalled(p, "retro") {
		t.Error("IsSkillInstalled = true after uninstall, want false")
	}
	if _, err := os.Stat(skillStubPath(stateDir)); !os.IsNotExist(err) {
		t.Errorf("stub still present after UninstallSkills: %v", err)
	}
}
