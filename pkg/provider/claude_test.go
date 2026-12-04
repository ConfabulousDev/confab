package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/hookconfig"
	"github.com/ConfabulousDev/confab/pkg/types"
)

func TestClaudeCodePaths(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)

	p := ClaudeCode{}

	stateDir, err := p.StateDir()
	if err != nil {
		t.Fatalf("StateDir() error = %v", err)
	}
	if stateDir != tmpDir {
		t.Fatalf("StateDir() = %q, want %q", stateDir, tmpDir)
	}

	projectsDir, err := p.ProjectsDir()
	if err != nil {
		t.Fatalf("ProjectsDir() error = %v", err)
	}
	if projectsDir != filepath.Join(tmpDir, "projects") {
		t.Fatalf("ProjectsDir() = %q", projectsDir)
	}

	settingsPath, err := p.SettingsPath()
	if err != nil {
		t.Fatalf("SettingsPath() error = %v", err)
	}
	if settingsPath != filepath.Join(tmpDir, "settings.json") {
		t.Fatalf("SettingsPath() = %q", settingsPath)
	}
}

func TestClaudeCodeValidateTranscriptPath(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)

	projectsDir := filepath.Join(tmpDir, "projects")
	if err := mkdirAll(projectsDir); err != nil {
		t.Fatalf("failed to create projects dir: %v", err)
	}

	p := ClaudeCode{}
	validPath := filepath.Join(projectsDir, "project", "session.jsonl")
	if err := p.ValidateTranscriptPath(validPath); err != nil {
		t.Fatalf("ValidateTranscriptPath(valid) error = %v", err)
	}

	if err := p.ValidateTranscriptPath("relative/session.jsonl"); err == nil {
		t.Fatal("expected error for relative path")
	}

	traversalPath := filepath.Join(projectsDir, "..", "..", "etc", "passwd")
	if err := p.ValidateTranscriptPath(traversalPath); err == nil {
		t.Fatal("expected error for path traversal")
	}

	// Raw, unnormalized ".." segments — the JSON attack shape. filepath.Join
	// would normalize this away, so build it by string concatenation to ensure
	// ValidateTranscriptPath sees the literal "..".
	rawTraversalPath := projectsDir + "/../../../etc/passwd"
	if err := p.ValidateTranscriptPath(rawTraversalPath); err == nil {
		t.Fatal("expected error for raw '..' traversal segments")
	}

	outsidePath := filepath.Join(filepath.Dir(tmpDir), "other", "session.jsonl")
	if err := p.ValidateTranscriptPath(outsidePath); err == nil {
		t.Fatal("expected error for path outside projects dir")
	}

	nonexistentParentPath := filepath.Join(projectsDir, "new-project", "session.jsonl")
	if err := p.ValidateTranscriptPath(nonexistentParentPath); err != nil {
		t.Fatalf("ValidateTranscriptPath(nonexistent parent) error = %v", err)
	}

	outsideDir := filepath.Join(filepath.Dir(tmpDir), "outside")
	if err := mkdirAll(outsideDir); err != nil {
		t.Fatalf("failed to create outside dir: %v", err)
	}
	linkPath := filepath.Join(projectsDir, "link-out")
	if err := os.Symlink(outsideDir, linkPath); err != nil {
		t.Fatalf("failed to create symlink: %v", err)
	}
	symlinkEscapePath := filepath.Join(linkPath, "session.jsonl")
	if err := p.ValidateTranscriptPath(symlinkEscapePath); err == nil {
		t.Fatal("expected error for symlink escape outside projects dir")
	}
}

func TestClaudeCodeMatchesProcess(t *testing.T) {
	p := ClaudeCode{}
	tests := []struct {
		name    string
		cmd     string
		matches bool
	}{
		{"Claude app", "/Applications/Claude.app/Contents/MacOS/Claude", true},
		{"claude binary", "claude --dangerously-skip-permissions", true},
		{"mixed case", "Claude", true},
		{"word boundary", "/usr/local/bin/claude-code", true},
		{"substring only", "claudette", false},
		{"unrelated", "zsh", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.MatchesProcess(tt.cmd); got != tt.matches {
				t.Fatalf("MatchesProcess(%q) = %v, want %v", tt.cmd, got, tt.matches)
			}
		})
	}
}

func mkdirAll(path string) error {
	return os.MkdirAll(path, 0700)
}

func TestClaudeCodeWriteHookResponse(t *testing.T) {
	var buf bytes.Buffer
	if err := (ClaudeCode{}).WriteHookResponse(&buf, true, "hello"); err != nil {
		t.Fatalf("WriteHookResponse() error = %v", err)
	}
	var got types.ClaudeHookResponse
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("response not valid JSON: %v", err)
	}
	if !got.Continue {
		t.Error("Continue = false, want true")
	}
	if !got.SuppressOutput {
		t.Error("SuppressOutput = false, want true")
	}
	if got.SystemMessage != "hello" {
		t.Errorf("SystemMessage = %q, want %q", got.SystemMessage, "hello")
	}
}

func TestClaudeCodeInstallSkills(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)

	if err := InstallSkills(ClaudeCode{}); err != nil {
		t.Fatalf("InstallSkills() error = %v", err)
	}
	for _, skill := range []string{"retro"} {
		path := filepath.Join(tmpDir, "skills", skill, "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("expected Claude %s skill at %s: %v", skill, path, err)
		}
		if !strings.Contains(string(data), "name: "+skill) {
			t.Fatalf("Claude %s skill missing name metadata:\n%s", skill, data)
		}
	}
}

func TestClaudeCodeName(t *testing.T) {
	if got := (ClaudeCode{}).Name(); got != NameClaudeCode {
		t.Fatalf("Name() = %q, want %q", got, NameClaudeCode)
	}
}

func TestClaudeCodeWalkUpToRoot(t *testing.T) {
	rootID, rootPath, err := ClaudeCode{}.WalkUpToRoot("any-session-id")
	if err != nil {
		t.Fatalf("WalkUpToRoot() error = %v", err)
	}
	if rootID != "any-session-id" {
		t.Errorf("rootID = %q, want identity input", rootID)
	}
	if rootPath != "" {
		t.Errorf("rootPath = %q, want empty (Claude has no separate root file)", rootPath)
	}
}

func TestClaudeCodeShouldSpawnForInput(t *testing.T) {
	in := SessionStart{ExternalID: "0199-some-session", TranscriptPath: "/tmp/x.jsonl"}
	if !(ClaudeCode{}).ShouldSpawnForInput(in) {
		t.Fatal("ShouldSpawnForInput must always return true for Claude Code")
	}
	// Even with a zero-value SessionStart, Claude must allow spawn.
	if !(ClaudeCode{}).ShouldSpawnForInput(SessionStart{}) {
		t.Fatal("ShouldSpawnForInput must allow spawn even for empty inputs")
	}
}

func TestClaudeCodeParseSessionHook(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)
	projectsDir := filepath.Join(tmpDir, "projects")
	if err := os.MkdirAll(projectsDir, 0700); err != nil {
		t.Fatalf("failed to set up projects dir: %v", err)
	}

	transcriptPath := filepath.Join(projectsDir, "demo", "session-abc.jsonl")
	payload := `{"session_id":"session-abc","transcript_path":"` + transcriptPath + `","cwd":"/work/here","hook_event_name":"SessionStart"}`

	got, err := (ClaudeCode{}).ParseSessionHook(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("ParseSessionHook() error = %v", err)
	}
	want := SessionStart{ExternalID: "session-abc", TranscriptPath: transcriptPath, CWD: "/work/here"}
	if got != want {
		t.Errorf("ParseSessionHook() = %+v, want %+v", got, want)
	}
}

func TestClaudeCodeParseSessionHookRejectsInvalid(t *testing.T) {
	if _, err := (ClaudeCode{}).ParseSessionHook(strings.NewReader("not json")); err == nil {
		t.Fatal("ParseSessionHook must reject malformed input")
	}

	// Missing transcript_path should be rejected (matches existing
	// ReadSessionHookInput contract).
	missing := `{"session_id":"abc"}`
	if _, err := (ClaudeCode{}).ParseSessionHook(strings.NewReader(missing)); err == nil {
		t.Fatal("ParseSessionHook must reject input missing transcript_path")
	}

	// A transcript_path outside the Claude projects dir is rejected at parse
	// time (the file-based postcondition: a usable path or an error).
	t.Setenv(ClaudeStateDirEnv, t.TempDir())
	outside := `{"session_id":"abc","transcript_path":"/etc/passwd"}`
	if _, err := (ClaudeCode{}).ParseSessionHook(strings.NewReader(outside)); err == nil {
		t.Fatal("ParseSessionHook must reject a transcript_path outside the projects dir")
	}
}

func TestClaudeCodeInstallHooksWritesSettings(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)

	p := ClaudeCode{}
	path, err := p.InstallHooks()
	if err != nil {
		t.Fatalf("InstallHooks() error = %v", err)
	}
	if !strings.HasSuffix(path, "settings.json") {
		t.Errorf("InstallHooks() path = %q, want suffix 'settings.json'", path)
	}

	data, err := os.ReadFile(filepath.Join(tmpDir, "settings.json"))
	if err != nil {
		t.Fatalf("settings.json not written: %v", err)
	}
	settings := string(data)
	// All four bundles must leave a fingerprint.
	for _, want := range []string{
		"hook session-start",
		"hook session-end",
		"hook pre-tool-use",
		"hook post-tool-use",
		"hook user-prompt-submit",
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings.json missing %q after InstallHooks()\n%s", want, settings)
		}
	}
}

func TestClaudeCodeUninstallHooksClearsSettings(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)
	// Pin a binary named confab: uninstall of the pre/post/user-prompt hooks
	// recognises only confab-named commands, and the test binary is not one.
	origBin := hookconfig.BinaryPath
	hookconfig.BinaryPath = func() (string, error) { return "/usr/local/bin/confab", nil }
	t.Cleanup(func() { hookconfig.BinaryPath = origBin })

	p := ClaudeCode{}
	if _, err := p.InstallHooks(); err != nil {
		t.Fatalf("InstallHooks() error = %v", err)
	}
	if _, err := p.UninstallHooks(); err != nil {
		t.Fatalf("UninstallHooks() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tmpDir, "settings.json"))
	if err != nil {
		t.Fatalf("settings.json missing: %v", err)
	}
	settings := string(data)
	for _, notWant := range []string{
		"hook session-start", "hook session-end", "hook pre-tool-use", "hook post-tool-use", "hook user-prompt-submit",
	} {
		if strings.Contains(settings, notWant) {
			t.Errorf("settings.json still contains %q after UninstallHooks()\n%s", notWant, settings)
		}
	}
}

// InstallHooks, IsHooksInstalled and UninstallHooks work on the same
// settings.json: install reads as installed, uninstall leaves the user's own
// content exactly as it was.
func TestClaudeCodeHooksRoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)
	origBin := hookconfig.BinaryPath
	hookconfig.BinaryPath = func() (string, error) { return "/usr/local/bin/confab", nil }
	t.Cleanup(func() { hookconfig.BinaryPath = origBin })
	settingsPath := filepath.Join(tmpDir, "settings.json")
	const user = `{"hooks":{"PreToolUse":[{"hooks":[{"command":"my-linter","type":"command"}],"matcher":"Bash"}]},"theme":"dark"}`
	if err := os.WriteFile(settingsPath, []byte(user), 0600); err != nil {
		t.Fatal(err)
	}

	p := ClaudeCode{}
	path, err := p.InstallHooks()
	if err != nil {
		t.Fatalf("InstallHooks() error = %v", err)
	}
	if path != settingsPath {
		t.Errorf("InstallHooks() path = %q, want %q", path, settingsPath)
	}
	if ok, err := p.IsHooksInstalled(); err != nil || !ok {
		t.Fatalf("IsHooksInstalled() after install = %v, %v; want true", ok, err)
	}
	if path, err = p.UninstallHooks(); err != nil {
		t.Fatalf("UninstallHooks() error = %v", err)
	}
	if path != settingsPath {
		t.Errorf("UninstallHooks() path = %q, want %q", path, settingsPath)
	}
	if ok, err := p.IsHooksInstalled(); err != nil || ok {
		t.Fatalf("IsHooksInstalled() after uninstall = %v, %v; want false", ok, err)
	}
	var got, want any
	data, _ := os.ReadFile(settingsPath)
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(user), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("settings.json after install+uninstall = %s, want the user's %s", data, user)
	}
}

// TestClaudeCodeIsHooksInstalled checks the provider reads its own
// settings.json: true only with every hook in every matcher entry. We
// hand-roll settings.json with confab-named commands so the underlying
// isConfabCommand check (which is binary-path-sensitive) returns true under
// test.
func TestClaudeCodeIsHooksInstalled(t *testing.T) {
	const full = `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook session-start --provider claude-code"}]}],
    "SessionEnd":   [{"matcher": "*", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook session-end --provider claude-code"}]}],
    "PreToolUse":   [{"matcher": "Bash", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook pre-tool-use"}]},
                     {"matcher": "mcp__github__create_pull_request", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook pre-tool-use"}]}],
    "PostToolUse":  [{"matcher": "Bash", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook post-tool-use"}]},
                     {"matcher": "mcp__github__create_pull_request", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook post-tool-use"}]}],
    "UserPromptSubmit": [{"hooks": [{"type":"command","command":"/usr/local/bin/confab hook user-prompt-submit"}]}]
  }
}`
	const missingUserPromptSubmit = `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook session-start --provider claude-code"}]}],
    "SessionEnd":   [{"matcher": "*", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook session-end --provider claude-code"}]}],
    "PreToolUse":   [{"matcher": "Bash", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook pre-tool-use"}]},
                     {"matcher": "mcp__github__create_pull_request", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook pre-tool-use"}]}],
    "PostToolUse":  [{"matcher": "Bash", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook post-tool-use"}]},
                     {"matcher": "mcp__github__create_pull_request", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook post-tool-use"}]}]
  }
}`
	const bashOnlyToolUse = `{
  "hooks": {
    "SessionStart": [{"matcher": "*", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook session-start"}]}],
    "SessionEnd":   [{"matcher": "*", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook session-end"}]}],
    "PreToolUse":   [{"matcher": "Bash", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook pre-tool-use"}]}],
    "PostToolUse":  [{"matcher": "Bash", "hooks": [{"type":"command","command":"/usr/local/bin/confab hook post-tool-use"}]}],
    "UserPromptSubmit": [{"hooks": [{"type":"command","command":"/usr/local/bin/confab hook user-prompt-submit"}]}]
  }
}`

	tests := []struct {
		name     string
		settings string // "" = no settings.json file
		want     bool
	}{
		{"no settings file", "", false},
		{"full install", full, true},
		{"missing one event", missingUserPromptSubmit, false},
		{"tool-use hooks missing the GitHub MCP entry", bashOnlyToolUse, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv(ClaudeStateDirEnv, tmpDir)
			if tt.settings != "" {
				if err := os.WriteFile(filepath.Join(tmpDir, "settings.json"), []byte(tt.settings), 0600); err != nil {
					t.Fatalf("failed to write settings: %v", err)
				}
			}
			got, err := (ClaudeCode{}).IsHooksInstalled()
			if err != nil {
				t.Fatalf("IsHooksInstalled() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("IsHooksInstalled() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetProcName(t *testing.T) {
	selfPID := os.Getpid()
	name := getProcName(selfPID)
	if name == "" {
		t.Fatalf("getProcName(%d) returned empty string", selfPID)
	}
	if strings.Contains(name, "/") {
		t.Errorf("getProcName(%d) = %q, should be basename not full path", selfPID, name)
	}
	if strings.Contains(name, " ") {
		t.Errorf("getProcName(%d) = %q, should be just process name not full cmdline", selfPID, name)
	}

	pid1 := getProcName(1)
	if pid1 == "" {
		t.Skip("PID 1 not accessible (container?), skipping")
	}
	if strings.Contains(pid1, "/") || strings.Contains(pid1, " ") {
		t.Errorf("getProcName(1) = %q, should be basename only", pid1)
	}

	bogus := getProcName(999999999)
	if bogus != "" {
		t.Errorf("getProcName(999999999) = %q, want empty string for non-existent PID", bogus)
	}
}
