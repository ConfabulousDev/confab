// ABOUTME: Tests for the provider-aware bundled skill installer.
// ABOUTME: Exercises stub/payload rendering, install, uninstall, backup, skip-identical, and failure safety.
package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/pathcanon"
)

var allSkillProviders = []string{SkillProviderClaude, SkillProviderCodex, SkillProviderOpencode, SkillProviderCursor}

func mustStub(t *testing.T, providerName, configDir, name string) string {
	t.Helper()
	stub, err := bundledSkillStub(providerName, configDir, name)
	if err != nil {
		t.Fatalf("bundledSkillStub(%q, %q, %q): %v", providerName, configDir, name, err)
	}
	return stub
}

func mustPayload(t *testing.T, providerName, configDir, stateDir, name string) string {
	t.Helper()
	payload, err := BundledSkillPayload(providerName, configDir, stateDir, name)
	if err != nil {
		t.Fatalf("BundledSkillPayload(%q, %q, %q, %q): %v", providerName, configDir, stateDir, name, err)
	}
	return payload
}

func readSkill(t *testing.T, stateDir string) string {
	t.Helper()
	got, err := os.ReadFile(SkillPath(stateDir, retroSkillName))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	return string(got)
}

// TestRetroStubTellsAgentToRunSkillsShow: every provider's installed stub
// points the agent at `confab skills show retro --provider <p>` for its own
// provider, allows that command, and carries none of the full instructions.
func TestRetroStubTellsAgentToRunSkillsShow(t *testing.T) {
	for _, p := range allSkillProviders {
		t.Run(p, func(t *testing.T) {
			stub := mustStub(t, p, "", retroSkillName)
			for _, want := range []string{
				"---\nname: retro\n",
				"disable-model-invocation: true",
				"argument-hint: <session-id> [optional question or focus]",
				"allowed-tools: Bash(confab skills show *), Bash(confab retro *), Bash(confab session download *), Read, Glob",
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
			if strings.Contains(stub, "RETRO_DIR") {
				t.Errorf("stub for %s must not inline the payload instructions:\n%s", p, stub)
			}
		})
	}
}

// TestRetroPayloadRendersPerProvider (kata jvwq): every provider's payload
// fetches with a bare `confab retro` (it picks its own output dir), offers the
// raw download on demand, and states what the condensed transcript holds.
// Only Claude and Codex get a local raw glob, rooted at the provider's state
// dir; Cursor and OpenCode go straight to the download.
func TestRetroPayloadRendersPerProvider(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state dir")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canon := pathcanon.CanonicalDir(stateDir)
	claudeGlob := "Glob: " + filepath.Join(canon, "projects", "**", "<external_id>.jsonl")
	codexGlob := "Glob: " + filepath.Join(canon, "sessions", "**", "rollout-*<external_id>.jsonl")
	tests := []struct {
		provider, wantGlob string
	}{
		{SkillProviderClaude, claudeGlob},
		{SkillProviderCodex, codexGlob},
		{SkillProviderOpencode, ""},
		{SkillProviderCursor, ""},
	}
	for _, tc := range tests {
		t.Run(tc.provider, func(t *testing.T) {
			payload := mustPayload(t, tc.provider, "", stateDir, retroSkillName)
			if strings.HasPrefix(payload, "---") || strings.Contains(payload, "allowed-tools:") {
				t.Errorf("payload must not carry frontmatter:\n%s", payload)
			}
			for _, want := range []string{
				"The user wants to retrospect on a session",
				"\nconfab retro --provider " + tc.provider + " <session-id>\n",
				"\nconfab session download --provider " + tc.provider + " --output-dir <retro-dir>/raw <session-id>\n",
				"including thinking",
				"tool inputs or outputs",
				"files it writes there (may be in subdirectories)",
			} {
				if !strings.Contains(payload, want) {
					t.Errorf("payload for %s must contain %q; got:\n%s", tc.provider, want, payload)
				}
			}
			if tc.wantGlob != "" && !strings.Contains(payload, tc.wantGlob) {
				t.Errorf("payload for %s must contain %q; got:\n%s", tc.provider, tc.wantGlob, payload)
			}
			if tc.wantGlob == "" && strings.Contains(payload, "Glob:") {
				t.Errorf("payload for %s must have no local raw glob; got:\n%s", tc.provider, payload)
			}
			for _, stale := range []string{
				"$ARGUMENTS",      // not substituted when printed by `confab skills show`
				"RETRO_DIR",       // retro picks its own dir
				"/tmp/retro",      // ditto
				"--max-chars",     // removed
				"thinking blocks", // thinking is already in the condensed transcript
				"~/.claude",       // the glob is rooted at the real state dir
				"~/.codex",
				`"transcript" field`, // response.json no longer carries it
			} {
				if strings.Contains(payload, stale) {
					t.Errorf("payload for %s must not contain %q; got:\n%s", tc.provider, stale, payload)
				}
			}
		})
	}
}

// TestBundledSkillPayloadRequiresStateDir: the local raw glob is rooted at
// the state dir, so rendering without one is an error, not a glob at "/".
func TestBundledSkillPayloadRequiresStateDir(t *testing.T) {
	if _, err := BundledSkillPayload(SkillProviderCodex, "", "", retroSkillName); err == nil {
		t.Error("BundledSkillPayload with an empty stateDir: want error")
	}
}

func TestBundledSkillRenderersRejectUnknownSkill(t *testing.T) {
	if _, err := BundledSkillPayload(SkillProviderClaude, "", t.TempDir(), "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("BundledSkillPayload(unknown) error = %v, want an error naming the skill", err)
	}
	if _, err := bundledSkillStub(SkillProviderClaude, "", "nope"); err == nil {
		t.Error("bundledSkillStub(unknown) returned nil error")
	}
	if err := installBundledSkill(t.TempDir(), SkillProviderClaude, "nope"); err == nil {
		t.Error("installBundledSkill(unknown) returned nil error")
	}
}

// TestBundledSkillRegistry: the one ordered registry drives the names (in
// install order, as a copy callers cannot mutate) and the unknown-skill error,
// which lists every available skill.
func TestBundledSkillRegistry(t *testing.T) {
	names := BundledSkillNames()
	if want := []string{retroSkillName}; !slices.Equal(names, want) {
		t.Fatalf("BundledSkillNames() = %v, want %v", names, want)
	}
	names[0] = "mutated"
	if got := BundledSkillNames()[0]; got != retroSkillName {
		t.Errorf("BundledSkillNames() must return a copy; registry now starts with %q", got)
	}

	_, err := lookupBundledSkill("nope")
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "available: "+retroSkillName) {
		t.Errorf("lookupBundledSkill(unknown) error = %v, want one naming the skill and listing %q", err, retroSkillName)
	}
	for _, name := range BundledSkillNames() {
		if _, err := lookupBundledSkill(name); err != nil {
			t.Errorf("lookupBundledSkill(%q) = %v, want every listed skill to resolve", name, err)
		}
	}
}

// TestInstallBundledSkill_SkipsWriteWhenIdentical: re-installing an
// up-to-date skill must not rewrite it (no mtime churn) and must not create
// a backup.
func TestInstallBundledSkill_SkipsWriteWhenIdentical(t *testing.T) {
	stateDir := t.TempDir()
	if err := installBundledSkill(stateDir, SkillProviderCodex, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}
	path := SkillPath(stateDir, retroSkillName)
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	if err := installBundledSkill(stateDir, SkillProviderCodex, retroSkillName); err != nil {
		t.Fatalf("second installBundledSkill() failed: %v", err)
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
	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}
	if err := installBundledSkill(stateDir, SkillProviderCodex, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}
	got := readSkill(t, stateDir)
	if want := mustStub(t, SkillProviderCodex, "", retroSkillName); got != want {
		t.Errorf("skill must hold the codex stub; got:\n%s", got)
	}
}

func TestInstallBundledSkill(t *testing.T) {
	stateDir := t.TempDir()

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Failed to read installed skill: %v", err)
	}

	if want := mustStub(t, SkillProviderClaude, stateDir, retroSkillName); string(content) != want {
		t.Errorf("installed skill must be the rendered stub; got:\n%s\nwant:\n%s", content, want)
	}
}

func TestInstallBundledSkill_CreatesParentDirs(t *testing.T) {
	stateDir := t.TempDir()

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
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

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}

	if err := uninstallBundledSkill(stateDir, retroSkillName); err != nil {
		t.Fatalf("uninstallBundledSkill() failed: %v", err)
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

	if err := uninstallBundledSkill(stateDir, retroSkillName); err != nil {
		t.Fatalf("uninstallBundledSkill() failed on non-existent skill: %v", err)
	}
}

func TestIsBundledSkillInstalled(t *testing.T) {
	stateDir := t.TempDir()

	if IsBundledSkillInstalled(stateDir, retroSkillName) {
		t.Error("IsBundledSkillInstalled() = true before install")
	}

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}

	if !IsBundledSkillInstalled(stateDir, retroSkillName) {
		t.Error("IsBundledSkillInstalled() = false after install")
	}
}

func TestInstallBundledSkill_BackupOnUpdate(t *testing.T) {
	stateDir := t.TempDir()

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	oldContent := "user customized content"
	if err := os.WriteFile(path, []byte(oldContent), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}

	bakContent, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("Backup file not created: %v", err)
	}
	if string(bakContent) != oldContent {
		t.Errorf("Backup content = %q, want %q", string(bakContent), oldContent)
	}
	if got, want := readSkill(t, stateDir), mustStub(t, SkillProviderClaude, stateDir, retroSkillName); got != want {
		t.Errorf("customized skill must be replaced by the stub; got:\n%s", got)
	}

	// A further install finds the file current: the single backup keeps the
	// user's content rather than being overwritten with the stub.
	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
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

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}

	path := SkillPath(stateDir, retroSkillName)
	customContent := "user customized content"
	if err := os.WriteFile(path, []byte(customContent), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := os.Mkdir(path+".bak", 0o755); err != nil {
		t.Fatalf("Mkdir(bakPath) failed: %v", err)
	}

	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err == nil {
		t.Fatal("installBundledSkill() returned nil, want error when backup write fails")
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

// TestRetroStubBakesConfigDirForClaude (kata jpdh): a Claude install bakes its
// own config dir into the stub's `confab skills show` command, so /retro run
// from a custom-dir Claude reaches that dir's bound backend. The dir is the
// canonical binding key, single-quoted for the shell.
func TestRetroStubBakesConfigDirForClaude(t *testing.T) {
	stateDir := t.TempDir()
	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}
	want := "confab skills show retro --provider claude-code --config-dir '" + pathcanon.CanonicalDir(stateDir) + "'\n"
	if got := readSkill(t, stateDir); !strings.Contains(got, want) {
		t.Errorf("claude stub must contain %q; got:\n%s", want, got)
	}
}

// TestRetroStubHasNoConfigDirForOtherProviders: only claude-code supports a
// custom config dir, so the other providers' stubs carry --provider only.
func TestRetroStubHasNoConfigDirForOtherProviders(t *testing.T) {
	for _, p := range []string{SkillProviderCodex, SkillProviderOpencode, SkillProviderCursor} {
		t.Run(p, func(t *testing.T) {
			stateDir := t.TempDir()
			if err := installBundledSkill(stateDir, p, retroSkillName); err != nil {
				t.Fatalf("installBundledSkill() failed: %v", err)
			}
			got := readSkill(t, stateDir)
			if strings.Contains(got, "--config-dir") {
				t.Errorf("%s stub must not carry --config-dir; got:\n%s", p, got)
			}
			if want := "confab skills show retro --provider " + p + "\n"; !strings.Contains(got, want) {
				t.Errorf("%s stub must contain %q; got:\n%s", p, want, got)
			}
		})
	}
}

// TestRetroStubQuotesConfigDirWithSpacesAndQuotes: a dir holding spaces or a
// single quote is rendered as one shell word.
func TestRetroStubQuotesConfigDirWithSpacesAndQuotes(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "my claude's dir")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}
	quoted := "'" + strings.ReplaceAll(pathcanon.CanonicalDir(stateDir), "'", `'\''`) + "'"
	if !strings.Contains(quoted, `my claude'\''s dir`) {
		t.Fatalf("test setup: unexpected quoted dir %q", quoted)
	}
	want := "--provider claude-code --config-dir " + quoted + "\n"
	if got := readSkill(t, stateDir); !strings.Contains(got, want) {
		t.Errorf("stub must contain %q; got:\n%s", want, got)
	}
}

// TestRetroStubBakesCanonicalDirForSymlink: installing through a symlinked
// path bakes the resolved dir, the same key bindings are stored under, so
// `confab setup --config-dir <link>` and a SessionStart refresh from the real
// dir render the same stub (no .bak churn).
func TestRetroStubBakesCanonicalDirForSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	viaLink := mustStub(t, SkillProviderClaude, link, retroSkillName)
	if viaReal := mustStub(t, SkillProviderClaude, real, retroSkillName); viaLink != viaReal {
		t.Errorf("stub via symlink differs from stub via real dir:\n%s\nvs\n%s", viaLink, viaReal)
	}
	if strings.Contains(viaLink, "'"+link+"'") {
		t.Errorf("stub must bake the canonical dir, not the symlink; got:\n%s", viaLink)
	}
}

// TestRetroPayloadCarriesProviderAndConfigDir: the payload's `confab retro`
// and `confab session download` commands carry the same --provider and
// --config-dir the stub passed to `confab skills show`, so both fetch from the
// stub's binding, and the Claude glob is rooted at that config dir.
func TestRetroPayloadCarriesProviderAndConfigDir(t *testing.T) {
	dir := t.TempDir()
	canon := pathcanon.CanonicalDir(dir)
	payload := mustPayload(t, SkillProviderClaude, dir, dir, retroSkillName)
	for _, want := range []string{
		"\nconfab retro --provider claude-code --config-dir '" + canon + "' <session-id>\n",
		"\nconfab session download --provider claude-code --config-dir '" + canon + "' --output-dir <retro-dir>/raw <session-id>\n",
		"Glob: " + filepath.Join(canon, "projects", "**", "<external_id>.jsonl"),
	} {
		if !strings.Contains(payload, want) {
			t.Errorf("payload must contain %q; got:\n%s", want, payload)
		}
	}
}

// TestInstallBundledSkill_RewritesStubWithoutConfigDir: a Claude stub from
// before kata jpdh (no --config-dir) counts as different and is rewritten.
func TestInstallBundledSkill_RewritesStubWithoutConfigDir(t *testing.T) {
	stateDir := t.TempDir()
	path := SkillPath(stateDir, retroSkillName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	oldStub := mustStub(t, SkillProviderClaude, "", retroSkillName)
	if err := os.WriteFile(path, []byte(oldStub), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installBundledSkill(stateDir, SkillProviderClaude, retroSkillName); err != nil {
		t.Fatalf("installBundledSkill() failed: %v", err)
	}
	if got := readSkill(t, stateDir); !strings.Contains(got, "--config-dir") {
		t.Errorf("old stub must be rewritten with --config-dir; got:\n%s", got)
	}
}

// TestShellSingleQuote: the result is one POSIX shell word that expands to
// exactly the input, including spaces, $, double quotes and single quotes.
func TestShellSingleQuote(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"/Users/me/.claude", `'/Users/me/.claude'`},
		{"/tmp/my dir", `'/tmp/my dir'`},
		{"/tmp/it's", `'/tmp/it'\''s'`},
		{`/tmp/$HOME "x"`, `'/tmp/$HOME "x"'`},
		{"", `''`},
	}
	for _, tc := range tests {
		if got := ShellSingleQuote(tc.in); got != tc.want {
			t.Errorf("ShellSingleQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
