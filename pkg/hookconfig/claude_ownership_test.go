package hookconfig

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/config"
)

// pinBinaryPath pins the binary path written into hook commands for the
// duration of the test.
func pinBinaryPath(t *testing.T, path string) {
	t.Helper()
	orig := BinaryPath
	BinaryPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { BinaryPath = orig })
}

// eventCommands returns every hook command under eventName, in file order.
func eventCommands(settings *config.ClaudeSettings, eventName string) []string {
	var cmds []string
	for _, entry := range settings.GetEventHooks(eventName) {
		entryMap, _ := entry.(map[string]any)
		hooks, _ := entryMap["hooks"].([]any)
		for _, h := range hooks {
			hookMap, _ := h.(map[string]any)
			if cmd, ok := hookMap["command"].(string); ok {
				cmds = append(cmds, cmd)
			}
		}
	}
	return cmds
}

func writeSettings(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
}

func readSettingsAt(t *testing.T, path string) *config.ClaudeSettings {
	t.Helper()
	settings, err := config.ReadSettingsAt(path)
	if err != nil {
		t.Fatalf("ReadSettingsAt: %v", err)
	}
	return settings
}

func assertCommands(t *testing.T, settings *config.ClaudeSettings, eventName string, want []string) {
	t.Helper()
	got := eventCommands(settings, eventName)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s commands = %q, want %q", eventName, got, want)
	}
}

// User hooks that merely contain "sync start", "sync stop", "hook session-start"
// or "hook session-end" are not Confabulous Code's and must survive uninstall,
// while the confab hook sharing their matcher entry is removed.
func TestUninstallSyncHooksKeepsUserHooksThatLookLikeConfab(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	writeSettings(t, settingsPath, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [
      {"type": "command", "command": "mytool sync start"},
      {"type": "command", "command": "mytool sync stop"},
      {"type": "command", "command": "othertool hook session-start"},
      {"type": "command", "command": "/usr/local/bin/confab hook session-start --provider claude-code"}
    ]}],
    "SessionEnd": [{"matcher": "*", "hooks": [
      {"type": "command", "command": "/usr/local/bin/confab hook session-end --provider claude-code"},
      {"type": "command", "command": "mytool sync stop"},
      {"type": "command", "command": "othertool hook session-end"}
    ]}]
  }
}`)

	if err := UninstallSyncHooks(settingsPath); err != nil {
		t.Fatalf("UninstallSyncHooks: %v", err)
	}

	settings := readSettingsAt(t, settingsPath)
	assertCommands(t, settings, "SessionStart", []string{
		"mytool sync start", "mytool sync stop", "othertool hook session-start",
	})
	assertCommands(t, settings, "SessionEnd", []string{
		"mytool sync stop", "othertool hook session-end",
	})
}

// With only look-alike user hooks present, uninstall owns nothing and must not
// rewrite the file at all.
func TestUninstallSyncHooksWithOnlyLookAlikeUserHooksLeavesFileUntouched(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	// Hand-formatted on purpose: a rewrite would re-indent it.
	original := `{"hooks": {"SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "mytool sync start"},
  {"type": "command", "command": "othertool hook session-start"}]}],
  "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "mytool sync stop"},
  {"type": "command", "command": "othertool hook session-end --provider claude-code"}]}]}}`
	writeSettings(t, settingsPath, original)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(settingsPath, past, past); err != nil {
		t.Fatal(err)
	}

	if err := UninstallSyncHooks(settingsPath); err != nil {
		t.Fatalf("UninstallSyncHooks: %v", err)
	}

	got, _ := os.ReadFile(settingsPath)
	if string(got) != original {
		t.Errorf("settings.json must be byte-identical\nwant: %s\ngot:  %s", original, got)
	}
	info, _ := os.Stat(settingsPath)
	if !info.ModTime().Equal(past) {
		t.Errorf("settings.json must not be rewritten (mtime changed to %v)", info.ModTime())
	}
}

// Legacy pre-v0.4.0 confab hooks ("confab sync start/stop") are still
// Confabulous Code's (basename confab), so uninstall removes them.
func TestUninstallSyncHooksRemovesLegacyConfabSyncStartStop(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	writeSettings(t, settingsPath, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "/opt/old/confab sync start"}]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/opt/old/confab sync stop"}]}]
  }
}`)

	if err := UninstallSyncHooks(settingsPath); err != nil {
		t.Fatalf("UninstallSyncHooks: %v", err)
	}

	settings := readSettingsAt(t, settingsPath)
	assertCommands(t, settings, "SessionStart", nil)
	assertCommands(t, settings, "SessionEnd", nil)
}

// A legacy "confab sync start/stop" install is not a current install, so
// `confab setup` reinstalls (upgrades) it.
func TestIsSyncHooksInstalledRejectsLegacySyncStartStop(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	writeSettings(t, settingsPath, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab sync start"}]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab sync stop"}]}]
  }
}`)

	ok, err := IsSyncHooksInstalled(settingsPath)
	if err != nil {
		t.Fatalf("IsSyncHooksInstalled: %v", err)
	}
	if ok {
		t.Error("IsSyncHooksInstalled = true for legacy 'confab sync start/stop' hooks; want false")
	}
}

// Look-alike user hooks never count as an installed confab hook.
func TestIsSyncHooksInstalledIgnoresLookAlikeUserHooks(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	writeSettings(t, settingsPath, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "othertool hook session-start"}]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "othertool hook session-end"}]}]
  }
}`)

	ok, err := IsSyncHooksInstalled(settingsPath)
	if err != nil {
		t.Fatalf("IsSyncHooksInstalled: %v", err)
	}
	if ok {
		t.Error("IsSyncHooksInstalled = true for 'othertool hook session-*' hooks; want false")
	}
}

// Installing over a legacy "confab sync start/stop" install replaces the
// legacy hook in place in its "*" entry: no duplicate, user hooks kept.
func TestInstallSyncHooksUpgradesLegacySyncStartStopInPlace(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	writeSettings(t, settingsPath, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [
      {"type": "command", "command": "mytool sync start"},
      {"type": "command", "command": "/usr/local/bin/confab sync start"}
    ]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab sync stop"}]}]
  }
}`)

	if err := InstallSyncHooks(settingsPath); err != nil {
		t.Fatalf("InstallSyncHooks: %v", err)
	}

	settings := readSettingsAt(t, settingsPath)
	if n := len(settings.GetEventHooks("SessionStart")); n != 1 {
		t.Errorf("SessionStart has %d matcher entries; want the single upgraded \"*\" entry", n)
	}
	assertCommands(t, settings, "SessionStart", []string{
		"mytool sync start",
		"/usr/local/bin/confab hook session-start --provider claude-code",
	})
	assertCommands(t, settings, "SessionEnd", []string{
		"/usr/local/bin/confab hook session-end --provider claude-code",
	})
	ok, err := IsSyncHooksInstalled(settingsPath)
	if err != nil {
		t.Fatalf("IsSyncHooksInstalled: %v", err)
	}
	if !ok {
		t.Error("IsSyncHooksInstalled = false after upgrading a legacy install; want true")
	}
}

// A binary not named confab (a renamed or dev build) still removes the sync
// hooks it wrote itself, in both the current and the pre-m9mb no-flag shape,
// but not another non-confab binary's look-alike hooks.
func TestUninstallSyncHooksRemovesHooksWrittenByRenamedBinary(t *testing.T) {
	pinBinaryPath(t, "/tmp/confab-dev")
	settingsPath := filepath.Join(t.TempDir(), "settings.json")

	if err := InstallSyncHooks(settingsPath); err != nil {
		t.Fatalf("InstallSyncHooks: %v", err)
	}
	if err := config.AtomicUpdateSettingsAt(settingsPath, func(settings *config.ClaudeSettings) error {
		entry := settings.GetEventHooks("SessionStart")[0].(map[string]any)
		entry["hooks"] = append(entry["hooks"].([]any),
			makeHook("command", "/tmp/confab-dev hook session-start"),
			makeHook("command", "/tmp/other-dev hook session-start"),
		)
		return nil
	}); err != nil {
		t.Fatalf("seed extra hooks: %v", err)
	}

	if err := UninstallSyncHooks(settingsPath); err != nil {
		t.Fatalf("UninstallSyncHooks: %v", err)
	}

	settings := readSettingsAt(t, settingsPath)
	assertCommands(t, settings, "SessionStart", []string{"/tmp/other-dev hook session-start"})
	assertCommands(t, settings, "SessionEnd", nil)
}

// Uninstall cannot tell which hooks it owns without the binary path, so a
// resolution failure is an error and the file is left alone.
func TestUninstallSyncHooksFailsWhenBinaryPathUnresolvable(t *testing.T) {
	orig := BinaryPath
	BinaryPath = func() (string, error) { return "", errors.New("no executable") }
	t.Cleanup(func() { BinaryPath = orig })

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	original := `{"hooks": {"SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook session-start"}]}]}}`
	writeSettings(t, settingsPath, original)

	if err := UninstallSyncHooks(settingsPath); err == nil {
		t.Fatal("UninstallSyncHooks error = nil; want the BinaryPath error")
	}
	got, _ := os.ReadFile(settingsPath)
	if string(got) != original {
		t.Errorf("settings.json changed despite the error\nwant: %s\ngot:  %s", original, got)
	}
}

// Installers propagate a BinaryPath failure instead of writing a broken hook.
func TestClaudeInstallersFailWhenBinaryPathUnresolvable(t *testing.T) {
	orig := BinaryPath
	BinaryPath = func() (string, error) { return "", errors.New("no executable") }
	t.Cleanup(func() { BinaryPath = orig })

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	for _, install := range []func(string) error{
		InstallSyncHooks, InstallPreToolUseHooks, InstallPostToolUseHooks, InstallUserPromptSubmitHook,
	} {
		if err := install(settingsPath); err == nil {
			t.Error("install error = nil; want the BinaryPath error")
		}
	}
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Errorf("settings.json must not be written when BinaryPath fails (stat err = %v)", err)
	}
}
