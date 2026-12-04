package hookconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ownsClaudeHook is the ownership rule for every Claude event: a command hook
// whose binary is named confab, or whose command is exactly one this binary
// writes (with or without the provider flag).
func TestOwnsClaudeHook(t *testing.T) {
	owned := ownsClaudeHook("/tmp/confab-dev")
	tests := []struct {
		name string
		hook map[string]any
		want bool
	}{
		{"confab-named binary, any subcommand", map[string]any{"type": "command", "command": "/usr/bin/confab save"}, true},
		{"confab-named legacy sync start", map[string]any{"type": "command", "command": "/opt/old/confab sync start"}, true},
		{"exact command this binary writes", map[string]any{"type": "command", "command": "/tmp/confab-dev hook pre-tool-use"}, true},
		{"exact sync command with the provider flag", map[string]any{"type": "command", "command": "/tmp/confab-dev hook session-end --provider claude-code"}, true},
		{"exact sync command without the provider flag", map[string]any{"type": "command", "command": "/tmp/confab-dev hook session-start"}, true},
		{"this binary with an unknown subcommand", map[string]any{"type": "command", "command": "/tmp/confab-dev hook other"}, false},
		{"another non-confab binary", map[string]any{"type": "command", "command": "/tmp/other-dev hook session-start"}, false},
		{"look-alike user hook", map[string]any{"type": "command", "command": "othertool hook pre-tool-use"}, false},
		{"not a command hook", map[string]any{"type": "url", "command": "/usr/bin/confab save"}, false},
		{"missing type", map[string]any{"command": "/usr/bin/confab save"}, false},
		{"command is not a string", map[string]any{"type": "command", "command": 42}, false},
		{"empty", map[string]any{}, false},
	}
	for _, tt := range tests {
		if got := owned(tt.hook); got != tt.want {
			t.Errorf("%s: owned(%v) = %v, want %v", tt.name, tt.hook, got, tt.want)
		}
	}
}

// Uninstall removes exactly the hooks Confabulous Code owns from every event,
// keeps user hooks that merely look like confab's (in the same entries) and
// drops the entries, events and "hooks" object it empties.
func TestUninstallClaudeHooksRemovesOnlyOwnedHooks(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "theme": "dark",
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [
      {"type": "command", "command": "mytool sync start"},
      {"type": "command", "command": "othertool hook session-start"},
      {"type": "command", "command": "/usr/local/bin/confab hook session-start --provider claude-code"}
    ]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook session-end --provider claude-code"}]}],
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [
        {"type": "command", "command": "/path/to/confab hook pre-tool-use"},
        {"type": "command", "command": "/other/tool check"}
      ]},
      {"matcher": "mcp__github__create_pull_request", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use"}]}],
    "PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "othertool hook post-tool-use"}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/usr/local/bin/confab hook user-prompt-submit"}]}]
  }
}`)

	mustUninstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	assertCommands(t, settings, "SessionStart", []string{"mytool sync start", "othertool hook session-start"})
	assertCommands(t, settings, "PreToolUse", []string{"/other/tool check"})
	assertCommands(t, settings, "PostToolUse", []string{"othertool hook post-tool-use"})
	if n := len(settings.GetEventHooks("PreToolUse")); n != 1 {
		t.Errorf("PreToolUse has %d entries, want 1 (the emptied MCP entry dropped)", n)
	}
	hooks, err := settings.GetHooksMap()
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"SessionEnd", "UserPromptSubmit"} {
		if _, ok := hooks[event]; ok {
			t.Errorf("emptied event %s must be removed, got %v", event, hooks[event])
		}
	}
	raw, _ := settings.MarshalJSON()
	if want := `"theme":"dark"`; !strings.Contains(string(raw), want) {
		t.Errorf("settings.json lost %s:\n%s", want, raw)
	}
}

// After uninstalling a full install nothing of confab's is left: no hooks
// object, no empty events.
func TestUninstallClaudeHooksAfterInstallRemovesHooksObject(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	mustInstallClaudeHooks(t, path)

	mustUninstallClaudeHooks(t, path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != "{}" && got != "{}\n" {
		t.Errorf("settings.json = %q, want an empty object", got)
	}
	if isClaudeHooksInstalled(t, path) {
		t.Error("IsClaudeHooksInstalled = true after uninstall; want false")
	}
}

// Legacy pre-v0.4.0 confab hooks ("confab sync start/stop") are still
// Confabulous Code's (basename confab), so uninstall removes them.
func TestUninstallClaudeHooksRemovesLegacyConfabSyncStartStop(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "/opt/old/confab sync start"}]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/opt/old/confab sync stop"}]}]
  }
}`)

	mustUninstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	assertCommands(t, settings, "SessionStart", nil)
	assertCommands(t, settings, "SessionEnd", nil)
}

// A binary not named confab (a renamed or dev build) removes the hooks it
// wrote itself from every event, in both the current and the pre-m9mb no-flag
// shape, but not another non-confab binary's look-alike hooks.
func TestUninstallClaudeHooksRemovesHooksWrittenByRenamedBinary(t *testing.T) {
	pinBinaryPath(t, "/tmp/confab-dev")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [
      {"type": "command", "command": "/tmp/confab-dev hook session-start --provider claude-code"},
      {"type": "command", "command": "/tmp/confab-dev hook session-start"},
      {"type": "command", "command": "/tmp/other-dev hook session-start"}
    ]}],
    "PreToolUse": [{"matcher": "Bash", "hooks": [
      {"type": "command", "command": "/tmp/confab-dev hook pre-tool-use"},
      {"type": "command", "command": "/tmp/other-dev hook pre-tool-use"}
    ]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/tmp/confab-dev hook user-prompt-submit"}]}]
  }
}`)

	mustUninstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	assertCommands(t, settings, "SessionStart", []string{"/tmp/other-dev hook session-start"})
	assertCommands(t, settings, "PreToolUse", []string{"/tmp/other-dev hook pre-tool-use"})
	assertCommands(t, settings, "UserPromptSubmit", nil)
}

// Entries and hooks uninstall cannot read are kept as they are, and so is a
// user entry that was already empty: uninstall drops only what it emptied.
func TestUninstallClaudeHooksKeepsMalformedAndEmptyUserEntries(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "hooks": {
    "SessionStart": [
      "not an object",
      {"matcher": "*"},
      {"matcher": "startup", "hooks": []},
      {"matcher": "*", "hooks": ["not a hook", {"type": "command", "command": "/usr/local/bin/confab hook session-start"}]},
      {"matcher": "resume", "hooks": "not an array"}
    ]
  }
}`)

	mustUninstallClaudeHooks(t, path)

	got := readSettingsAt(t, path).GetEventHooks("SessionStart")
	if len(got) != 5 {
		t.Fatalf("SessionStart has %d entries, want all 5 kept: %v", len(got), got)
	}
	if got[0] != "not an object" {
		t.Errorf("entry 0 = %v, want the malformed entry kept", got[0])
	}
	if hooks := got[2].(map[string]any)["hooks"].([]any); len(hooks) != 0 {
		t.Errorf("entry 2 hooks = %v, want the user's empty list kept", hooks)
	}
	hooks := got[3].(map[string]any)["hooks"].([]any)
	if len(hooks) != 1 || hooks[0] != "not a hook" {
		t.Errorf("entry 3 hooks = %v, want only the malformed hook kept", hooks)
	}
	if got[4].(map[string]any)["hooks"] != "not an array" {
		t.Errorf("entry 4 = %v, want its malformed hooks value kept", got[4])
	}
}

// With nothing confab-owned present, uninstall must not rewrite the file at
// all (kata 2n1f), even when user hooks look like confab's, and must not add
// a "hooks" object to settings that have none.
func TestUninstallClaudeHooksWithNothingOwnedLeavesFileUntouched(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	for name, original := range map[string]string{
		// Hand-formatted on purpose: a rewrite would re-indent it.
		"look-alike user hooks": `{"hooks": {"SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "mytool sync start"},
  {"type": "command", "command": "othertool hook session-start"}]}],
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "my-linter"}]}],
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "othertool hook user-prompt-submit"}]}]},
  "theme": "dark"}`,
		"no hooks key": `{  "someOtherSetting": "value" }`,
	} {
		t.Run(name, func(t *testing.T) {
			path := tempSettingsPath(t)
			writeSettings(t, path, original)
			mtime := backdate(t, path)

			mustUninstallClaudeHooks(t, path)

			assertUntouched(t, path, original, mtime)
		})
	}
}

// Uninstall with no settings.json creates nothing: no file, no directory.
func TestUninstallClaudeHooksWithNoSettingsCreatesNothing(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	dir := filepath.Join(t.TempDir(), "claude")
	path := filepath.Join(dir, "settings.json")

	mustUninstallClaudeHooks(t, path)

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("uninstall must not create the settings dir (stat err = %v)", err)
	}
}

// Uninstall cannot tell which hooks it owns without the binary path, so a
// resolution failure is an error and the file is left alone.
func TestUninstallClaudeHooksFailsWhenBinaryPathUnresolvable(t *testing.T) {
	failBinaryPath(t)
	path := tempSettingsPath(t)
	original := `{"hooks": {"SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook session-start"}]}]}}`
	writeSettings(t, path, original)
	mtime := backdate(t, path)

	if _, err := UninstallClaudeHooks(path); err == nil {
		t.Fatal("UninstallClaudeHooks error = nil; want the BinaryPath error")
	}
	assertUntouched(t, path, original, mtime)
}
