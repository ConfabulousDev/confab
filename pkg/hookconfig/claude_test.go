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

// failBinaryPath makes BinaryPath fail for the duration of the test.
func failBinaryPath(t *testing.T) {
	t.Helper()
	orig := BinaryPath
	BinaryPath = func() (string, error) { return "", errors.New("no executable") }
	t.Cleanup(func() { BinaryPath = orig })
}

// tempSettingsPath returns a settings.json path in a fresh temp dir. The file
// does not exist yet.
func tempSettingsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "settings.json")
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

// backdate sets path's mtime an hour into the past and returns it, so a test
// can tell whether the file was rewritten.
func backdate(t *testing.T, path string) time.Time {
	t.Helper()
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	return past
}

// assertUntouched fails unless path still holds exactly original with mtime.
func assertUntouched(t *testing.T, path, original string, mtime time.Time) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if string(got) != original {
		t.Errorf("settings.json must be byte-identical\nwant: %s\ngot:  %s", original, got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Errorf("settings.json must not be rewritten (mtime changed to %v)", info.ModTime())
	}
}

func mustInstallClaudeHooks(t *testing.T, path string) {
	t.Helper()
	got, err := InstallClaudeHooks(path)
	if err != nil {
		t.Fatalf("InstallClaudeHooks: %v", err)
	}
	if got != path {
		t.Errorf("InstallClaudeHooks returned %q, want %q", got, path)
	}
}

func mustUninstallClaudeHooks(t *testing.T, path string) {
	t.Helper()
	got, err := UninstallClaudeHooks(path)
	if err != nil {
		t.Fatalf("UninstallClaudeHooks: %v", err)
	}
	if got != path {
		t.Errorf("UninstallClaudeHooks returned %q, want %q", got, path)
	}
}

func isClaudeHooksInstalled(t *testing.T, path string) bool {
	t.Helper()
	ok, err := IsClaudeHooksInstalled(path)
	if err != nil {
		t.Fatalf("IsClaudeHooksInstalled: %v", err)
	}
	return ok
}

// fullClaudeInstall is a complete install as this binary writes it, for a
// binary at /usr/local/bin/confab.
const fullClaudeInstall = `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook session-start --provider claude-code"}]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook session-end --provider claude-code"}]}],
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use"}]},
      {"matcher": "mcp__github__create_pull_request", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use"}]}],
    "PostToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook post-tool-use"}]},
      {"matcher": "mcp__github__create_pull_request", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook post-tool-use"}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/usr/local/bin/confab hook user-prompt-submit"}]}]
  }
}`

func TestIsConfabCommand(t *testing.T) {
	tests := []struct {
		command string
		want    bool
	}{
		{"/usr/local/bin/confab save", true},
		{"confab save", true},
		{"confab", true},
		{"/home/user/.local/bin/confab", true},
		{"/usr/bin/notconfab save", false},
		{"/home/confab/bin/other-tool save", false},
		{"", false},
		{"myconfab save", false},
	}
	for _, tt := range tests {
		if got := isConfabCommand(tt.command); got != tt.want {
			t.Errorf("isConfabCommand(%q) = %v, want %v", tt.command, got, tt.want)
		}
	}
}

// The installed settings.json is byte-for-byte what earlier releases wrote:
// the same commands, entries, matchers and order, and no "matcher" key on the
// UserPromptSubmit entry.
func TestInstallClaudeHooksWritesExactSettingsJSON(t *testing.T) {
	pinBinaryPath(t, "/usr/bin/confab")
	path := tempSettingsPath(t)

	mustInstallClaudeHooks(t, path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("settings.json not written: %v", err)
	}
	want := `{
  "hooks": {
    "PostToolUse": [
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook post-tool-use",
            "type": "command"
          }
        ],
        "matcher": "Bash"
      },
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook post-tool-use",
            "type": "command"
          }
        ],
        "matcher": "mcp__github__create_pull_request"
      }
    ],
    "PreToolUse": [
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook pre-tool-use",
            "type": "command"
          }
        ],
        "matcher": "Bash"
      },
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook pre-tool-use",
            "type": "command"
          }
        ],
        "matcher": "mcp__github__create_pull_request"
      }
    ],
    "SessionEnd": [
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook session-end --provider claude-code",
            "type": "command"
          }
        ],
        "matcher": "*"
      }
    ],
    "SessionStart": [
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook session-start --provider claude-code",
            "type": "command"
          }
        ],
        "matcher": "*"
      }
    ],
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "command": "/usr/bin/confab hook user-prompt-submit",
            "type": "command"
          }
        ]
      }
    ]
  }
}`
	if strings.TrimSpace(string(data)) != want {
		t.Fatalf("settings JSON changed:\n%s", data)
	}
	if !isClaudeHooksInstalled(t, path) {
		t.Error("IsClaudeHooksInstalled = false right after InstallClaudeHooks; want true")
	}
}

// Installing over a complete install changes nothing and does not rewrite the
// file.
func TestInstallClaudeHooksTwiceLeavesFileUntouched(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	mustInstallClaudeHooks(t, path)
	first, _ := os.ReadFile(path)
	mtime := backdate(t, path)

	mustInstallClaudeHooks(t, path)

	assertUntouched(t, path, string(first), mtime)
}

// Every user hook, matcher entry, unknown field and unrelated setting
// survives the install; confab's hook joins the user's entry for its matcher.
func TestInstallClaudeHooksPreservesUserContent(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "theme": "dark",
  "hooks": {
    "SessionEnd": [{
      "matcher": "*",
      "unknownMatcherField": "kept",
      "hooks": [{"type": "command", "command": "/usr/bin/other-tool log", "timeout": 5000, "environment": {"FOO": "bar"}}]
    }],
    "PreToolUse": [{"matcher": "Write", "hooks": [{"type": "command", "command": "my-linter"}]}],
    "Notification": [{"hooks": [{"type": "command", "command": "notify-me"}]}]
  }
}`)

	mustInstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	assertCommands(t, settings, "SessionEnd", []string{
		"/usr/bin/other-tool log",
		"/usr/local/bin/confab hook session-end --provider claude-code",
	})
	assertCommands(t, settings, "PreToolUse", []string{
		"my-linter",
		"/usr/local/bin/confab hook pre-tool-use",
		"/usr/local/bin/confab hook pre-tool-use",
	})
	assertCommands(t, settings, "Notification", []string{"notify-me"})

	raw, err := settings.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"theme":"dark"`, `"unknownMatcherField":"kept"`, `"timeout":5000`, `"environment":{"FOO":"bar"}`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("settings.json lost %s:\n%s", want, raw)
		}
	}
	entry := settings.GetEventHooks("PreToolUse")[0].(map[string]any)
	if entry["matcher"] != "Write" {
		t.Errorf("PreToolUse[0] matcher = %v, want the user's Write entry kept first", entry["matcher"])
	}
}

// A confab hook already in an entry is replaced in place, whatever its shape
// (an old "confab save", the pre-m9mb no-flag form, the legacy
// "confab sync start"): one hook per entry, no duplicate, user hooks kept in
// order.
func TestInstallClaudeHooksReplacesOwnedHookInPlace(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [
      {"type": "command", "command": "mytool sync start"},
      {"type": "command", "command": "/usr/local/bin/confab sync start"},
      {"type": "command", "command": "after-confab"}
    ]}],
    "SessionEnd": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook session-end"}]}],
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use --provider claude-code"}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/old/path/confab save"}]}]
  }
}`)

	mustInstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	if n := len(settings.GetEventHooks("SessionStart")); n != 1 {
		t.Errorf("SessionStart has %d matcher entries; want the single upgraded \"*\" entry", n)
	}
	assertCommands(t, settings, "SessionStart", []string{
		"mytool sync start",
		"/usr/local/bin/confab hook session-start --provider claude-code",
		"after-confab",
	})
	assertCommands(t, settings, "SessionEnd", []string{"/usr/local/bin/confab hook session-end --provider claude-code"})
	assertCommands(t, settings, "PreToolUse", []string{"/usr/local/bin/confab hook pre-tool-use", "/usr/local/bin/confab hook pre-tool-use"})
	assertCommands(t, settings, "UserPromptSubmit", []string{"/usr/local/bin/confab hook user-prompt-submit"})
	if !isClaudeHooksInstalled(t, path) {
		t.Error("IsClaudeHooksInstalled = false after upgrading an old install; want true")
	}
}

// A build whose binary is not named confab replaces the hooks it wrote itself
// rather than appending a second copy on every install.
func TestInstallClaudeHooksByRenamedBinaryIsIdempotent(t *testing.T) {
	pinBinaryPath(t, "/tmp/confab-dev")
	path := tempSettingsPath(t)

	mustInstallClaudeHooks(t, path)
	mustInstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	assertCommands(t, settings, "SessionStart", []string{"/tmp/confab-dev hook session-start --provider claude-code"})
	assertCommands(t, settings, "PreToolUse", []string{"/tmp/confab-dev hook pre-tool-use", "/tmp/confab-dev hook pre-tool-use"})
	assertCommands(t, settings, "UserPromptSubmit", []string{"/tmp/confab-dev hook user-prompt-submit"})
}

// The matcher decides which entry a hook joins: an entry with another matcher,
// a null matcher, or (for UserPromptSubmit) any matcher key at all is not
// confab's, so a new entry is appended and the user's is left alone.
// Entries that are not objects are kept as they are.
func TestInstallClaudeHooksUsesOnlyTheEntryForItsMatcher(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	writeSettings(t, path, `{
  "hooks": {
    "SessionStart": ["not an object", {"matcher": null, "hooks": []}, {"matcher": "*", "hooks": []}],
    "UserPromptSubmit": [{"matcher": "*", "hooks": []}, {"matcher": null, "hooks": []}]
  }
}`)

	mustInstallClaudeHooks(t, path)

	settings := readSettingsAt(t, path)
	start := settings.GetEventHooks("SessionStart")
	if len(start) != 3 {
		t.Fatalf("SessionStart has %d entries, want the 3 existing ones (confab joins the \"*\" entry)", len(start))
	}
	if start[0] != "not an object" {
		t.Errorf("SessionStart[0] = %v, want the malformed entry kept as-is", start[0])
	}
	if hooks := start[1].(map[string]any)["hooks"].([]any); len(hooks) != 0 {
		t.Errorf("the null-matcher entry got %d hooks, want 0", len(hooks))
	}
	assertCommands(t, settings, "SessionStart", []string{"/usr/local/bin/confab hook session-start --provider claude-code"})

	ups := settings.GetEventHooks("UserPromptSubmit")
	if len(ups) != 3 {
		t.Fatalf("UserPromptSubmit has %d entries, want 2 user entries + 1 new matcherless entry", len(ups))
	}
	last := ups[2].(map[string]any)
	if _, has := last["matcher"]; has {
		t.Errorf("new UserPromptSubmit entry has a matcher key: %v", last)
	}
	assertCommands(t, settings, "UserPromptSubmit", []string{"/usr/local/bin/confab hook user-prompt-submit"})
}

// The whole install is one settings.json update: when "hooks" is not an
// object nothing is written at all.
func TestInstallClaudeHooksWritesNothingWhenHooksIsNotAnObject(t *testing.T) {
	pinBinaryPath(t, "/usr/local/bin/confab")
	path := tempSettingsPath(t)
	original := `{"hooks": ["not", "an", "object"]}`
	writeSettings(t, path, original)
	mtime := backdate(t, path)

	_, err := InstallClaudeHooks(path)
	if !errors.Is(err, config.ErrHooksTypeMismatch) {
		t.Fatalf("InstallClaudeHooks error = %v, want ErrHooksTypeMismatch", err)
	}
	assertUntouched(t, path, original, mtime)
}

// Install propagates a BinaryPath failure instead of writing a broken hook.
func TestInstallClaudeHooksFailsWhenBinaryPathUnresolvable(t *testing.T) {
	failBinaryPath(t)
	path := tempSettingsPath(t)

	if _, err := InstallClaudeHooks(path); err == nil {
		t.Fatal("InstallClaudeHooks error = nil; want the BinaryPath error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("settings.json must not be written when BinaryPath fails (stat err = %v)", err)
	}
}

// "Installed" means every (event, matcher) pair carries confab's hook for that
// event, so `confab setup` completes a partial or outdated install.
func TestIsClaudeHooksInstalled(t *testing.T) {
	// replace returns fullClaudeInstall with old swapped for new.
	replace := func(old, new string) string {
		if !strings.Contains(fullClaudeInstall, old) {
			t.Fatalf("fixture does not contain %q", old)
		}
		return strings.Replace(fullClaudeInstall, old, new, 1)
	}
	mcpPre := `]},
      {"matcher": "mcp__github__create_pull_request", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use"}]}],`
	ups := `"UserPromptSubmit": [{"hooks": [`

	tests := []struct {
		name     string
		settings string // "" = no settings.json
		want     bool
	}{
		{"no settings file", "", false},
		{"empty settings", `{}`, false},
		{"full install", fullClaudeInstall, true},
		{"pre-m9mb sync hooks without --provider still count", replace(" hook session-start --provider claude-code", " hook session-start"), true},
		{"PreToolUse missing its GitHub MCP entry", replace(mcpPre, "]}],"), false},
		{"UserPromptSubmit hook in an entry with a matcher", replace(ups, `"UserPromptSubmit": [{"matcher": "*", "hooks": [`), false},
		{"PreToolUse hook under the wrong matcher", replace(`"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use"}]`, `"matcher": "Write", "hooks": [{"type": "command", "command": "/usr/local/bin/confab hook pre-tool-use"}]`), false},
		{"wrong subcommand in an entry", replace("confab hook user-prompt-submit", "confab hook post-tool-use"), false},
		{"legacy confab sync start", replace("confab hook session-start --provider claude-code", "confab sync start"), false},
		{"look-alike user hook", replace("/usr/local/bin/confab hook session-end", "othertool hook session-end"), false},
		{"malformed entries and hooks are skipped", replace(`"SessionStart": [{"matcher": "*", "hooks": [`, `"SessionStart": ["junk", {"matcher": "*", "hooks": "junk"}, {"matcher": "*", "hooks": ["junk", `), true},
		{"hook type is not command", replace(`{"type": "command", "command": "/usr/local/bin/confab hook session-start`, `{"type": "url", "command": "/usr/local/bin/confab hook session-start`), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := tempSettingsPath(t)
			if tt.settings != "" {
				writeSettings(t, path, tt.settings)
			}
			if got := isClaudeHooksInstalled(t, path); got != tt.want {
				t.Errorf("IsClaudeHooksInstalled = %v, want %v", got, tt.want)
			}
		})
	}
}

// An unreadable settings.json is an error, not "not installed".
func TestIsClaudeHooksInstalledReportsUnparseableSettings(t *testing.T) {
	path := tempSettingsPath(t)
	writeSettings(t, path, `{not json`)
	if _, err := IsClaudeHooksInstalled(path); err == nil {
		t.Error("IsClaudeHooksInstalled error = nil for invalid JSON; want an error")
	}
}
