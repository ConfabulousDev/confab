// ABOUTME: Tests that SessionStart refreshes the bundled skill stub for every provider,
// ABOUTME: into the session's own Claude config dir, without announcing anything.
package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/pathcanon"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/types"
	"github.com/ConfabulousDev/confab/pkg/utils"
)

const skillHookSessionID = "11111111-2222-3333-4444-555555555555"

// setupSkillHookEnv isolates HOME, the confab config, and the Claude/Codex
// state dirs, and stubs daemon spawning. It returns the default Claude and
// Codex dirs.
func setupSkillHookEnv(t *testing.T) (claudeDir, codexDir string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CONFAB_CONFIG_PATH", filepath.Join(home, ".confab", "config.json"))
	claudeDir = filepath.Join(home, ".claude")
	codexDir = filepath.Join(home, ".codex")
	t.Setenv(provider.ClaudeStateDirEnv, claudeDir)
	t.Setenv(provider.CodexStateDirEnv, codexDir)
	if err := os.MkdirAll(filepath.Join(home, ".confab", "sync"), 0o700); err != nil {
		t.Fatalf("mkdir sync dir: %v", err)
	}
	origSpawn := spawnDaemonFunc
	spawnDaemonFunc = func(*daemonLaunchInput) error { return nil }
	t.Cleanup(func() { spawnDaemonFunc = origSpawn })
	return claudeDir, codexDir
}

// runSessionStartAs runs the SessionStart hook for providerName with stdin in
// and returns the hook response it wrote.
func runSessionStartAs(t *testing.T, providerName string, in []byte) []byte {
	t.Helper()
	orig := hookProviderName
	hookProviderName = providerName
	t.Cleanup(func() { hookProviderName = orig })
	var out bytes.Buffer
	if err := sessionStartFromReader(bytes.NewReader(in), &out); err != nil {
		t.Fatalf("session-start --provider %s: %v", providerName, err)
	}
	return out.Bytes()
}

// claudeSessionInput builds a Claude SessionStart payload whose transcript
// lives under configDir/projects (creating the project dir).
func claudeSessionInput(t *testing.T, configDir string) []byte {
	t.Helper()
	transcript := filepath.Join(configDir, "projects", "enc-cwd", skillHookSessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	b, err := json.Marshal(map[string]string{
		"session_id":      skillHookSessionID,
		"transcript_path": transcript,
		"cwd":             "/work",
		"hook_event_name": "SessionStart",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func writeClaudeBinding(t *testing.T, dir string) {
	t.Helper()
	if err := config.SetBindingCredentials(provider.BindingFor(provider.NameClaudeCode, dir), "https://b1.example", "cfb_test_abcdefghijklmnopqrstuvwxyz"); err != nil {
		t.Fatalf("SetBindingCredentials: %v", err)
	}
}

// assertSkillIsStub checks that stateDir holds the current stub for
// providerName in that dir: re-running the installer must leave it unchanged
// (the installer skips a file that already holds its rendered stub). A Claude
// stub must also carry the dir itself as --config-dir (kata jpdh), so /retro
// targets that dir's backend binding.
func assertSkillIsStub(t *testing.T, stateDir, providerName string) {
	t.Helper()
	path := config.SkillPath(stateDir, "retro")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("SessionStart must install the %s skill in %s: %v", providerName, stateDir, err)
	}
	if err := config.InstallBundledSkill(stateDir, providerName, "retro"); err != nil {
		t.Fatalf("InstallBundledSkill: %v", err)
	}
	if again, err := os.ReadFile(path); err != nil || string(again) != string(got) {
		t.Errorf("SessionStart must write the current %s stub; got:\n%s\nwant:\n%s", providerName, got, again)
	}
	if providerName == provider.NameClaudeCode {
		want := "--config-dir " + utils.ShellSingleQuote(pathcanon.CanonicalDir(stateDir))
		if !strings.Contains(string(got), want) {
			t.Errorf("claude stub in %s must carry %q; got:\n%s", stateDir, want, got)
		}
	}
}

func assertNoSkill(t *testing.T, stateDir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Dir(config.SkillPath(stateDir, "retro"))); !os.IsNotExist(err) {
		t.Errorf("SessionStart must not touch skills in %s (stat err = %v)", stateDir, err)
	}
}

// TestClaudeSessionStart_RefreshesSkillInSessionConfigDir: with bindings, a
// Claude session whose transcript lives under custom dir C1 refreshes
// C1/skills, not the default dir.
func TestClaudeSessionStart_RefreshesSkillInSessionConfigDir(t *testing.T) {
	claudeDir, _ := setupSkillHookEnv(t)
	// C1 nests under the default dir yet is a distinct config dir; a bound dir
	// outside it is covered in hook_bound_dir_test.go.
	customDir := filepath.Join(claudeDir, "custom")
	in := claudeSessionInput(t, customDir)
	writeClaudeBinding(t, customDir)

	runSessionStartAs(t, provider.NameClaudeCode, in)

	assertSkillIsStub(t, customDir, provider.NameClaudeCode)
	assertNoSkill(t, claudeDir)
}

// TestClaudeSessionStart_NoBindings_RefreshesDefaultDir: without bindings the
// session belongs to the default dir.
func TestClaudeSessionStart_NoBindings_RefreshesDefaultDir(t *testing.T) {
	claudeDir, _ := setupSkillHookEnv(t)

	runSessionStartAs(t, provider.NameClaudeCode, claudeSessionInput(t, claudeDir))

	assertSkillIsStub(t, claudeDir, provider.NameClaudeCode)
}

// TestSessionStart_OverwritesStaleSkill: every provider replaces an outdated
// skill on SessionStart (keeping one backup), even when the hook input is
// unusable and no daemon starts.
func TestSessionStart_OverwritesStaleSkill(t *testing.T) {
	for _, providerName := range []string{provider.NameClaudeCode, provider.NameCodex} {
		t.Run(providerName, func(t *testing.T) {
			claudeDir, codexDir := setupSkillHookEnv(t)
			stateDir := claudeDir
			if providerName == provider.NameCodex {
				stateDir = codexDir
			}
			path := config.SkillPath(stateDir, "retro")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			const stale = "OLD CONFAB TEMPLATE v1\n"
			if err := os.WriteFile(path, []byte(stale), 0o644); err != nil {
				t.Fatal(err)
			}

			runSessionStartAs(t, providerName, []byte(`{}`))

			assertSkillIsStub(t, stateDir, providerName)
			bak, err := os.ReadFile(path + ".bak")
			if err != nil || string(bak) != stale {
				t.Errorf("stale skill must be backed up once: got %q, err %v", bak, err)
			}
		})
	}
}

// TestClaudeSessionStart_DoesNotAnnounce: installing a missing skill is
// silent; the response carries no systemMessage.
func TestClaudeSessionStart_DoesNotAnnounce(t *testing.T) {
	claudeDir, _ := setupSkillHookEnv(t)

	out := runSessionStartAs(t, provider.NameClaudeCode, claudeSessionInput(t, claudeDir))

	var resp types.ClaudeHookResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("decode hook response %q: %v", out, err)
	}
	if resp.SystemMessage != "" {
		t.Errorf("SessionStart must not announce anything; systemMessage = %q", resp.SystemMessage)
	}
	if !resp.Continue {
		t.Error("hook response must still continue")
	}
	assertSkillIsStub(t, claudeDir, provider.NameClaudeCode)
}
