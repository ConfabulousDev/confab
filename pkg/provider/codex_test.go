package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ConfabulousDev/confab/pkg/hookconfig"
	"github.com/ConfabulousDev/confab/pkg/types"
)

func TestCodexSessionIDFromRolloutPath(t *testing.T) {
	id := "019e1edf-5437-7ea1-9cde-2e2a781e29ba"
	path := filepath.Join("/tmp", "rollout-2026-05-12T18-06-53-"+id+".jsonl")

	got, ok := Codex{}.SessionIDFromRolloutPath(path)
	if !ok {
		t.Fatal("expected rollout path to match")
	}
	if got != id {
		t.Fatalf("SessionIDFromRolloutPath() = %q, want %q", got, id)
	}
}

func TestCodexReadHookInputAllowsNullTranscriptPath(t *testing.T) {
	input := strings.NewReader(`{"session_id":"019e1edf-5437-7ea1-9cde-2e2a781e29ba","transcript_path":null}`)

	got, err := Codex{}.ReadHookInput(input)
	if err != nil {
		t.Fatalf("ReadHookInput() error = %v", err)
	}
	if got.TranscriptPath != "" {
		t.Fatalf("TranscriptPath = %q, want empty string", got.TranscriptPath)
	}
}

func TestCodexScanSessionsFiltersSubagents(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "12")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("failed to create sessions dir: %v", err)
	}

	userID := "11111111-1111-1111-1111-111111111111"
	subagentID := "22222222-2222-2222-2222-222222222222"
	memoryID := "33333333-3333-3333-3333-333333333333"

	writeCodexRollout(t, sessionsDir, userID, `"thread_source":"user","cwd":"/work/user"`)
	writeCodexRollout(t, sessionsDir, subagentID, `"thread_source":"subagent","cwd":"/work/agent","agent_role":"reviewer"`)
	writeCodexRollout(t, sessionsDir, memoryID, `"thread_source":"memory_consolidation","cwd":"/work/memory"`)

	sessions, err := Codex{}.scanCodexSessions()
	if err != nil {
		t.Fatalf("scanCodexSessions() error = %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("expected 1 top-level user session, got %d", len(sessions))
	}
	if sessions[0].SessionID != userID {
		t.Fatalf("SessionID = %q, want %q", sessions[0].SessionID, userID)
	}
	if sessions[0].CWD != "/work/user" {
		t.Fatalf("CWD = %q", sessions[0].CWD)
	}
}

// TestCodexFindSessionByIDResolvesMalformedRolloutByFilename pins that the
// lookup matches on the rollout filename alone: a malformed session_meta (or
// one whose id differs from the filename) must not fail a valid match.
func TestCodexFindSessionByIDResolvesMalformedRolloutByFilename(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{"malformed session_meta", `{"type":"session_meta","payload":` + "\n"},
		{"session_meta id differs", `{"type":"session_meta","payload":{"id":"different-id","thread_source":"user","cwd":"/work/user"}}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv(CodexStateDirEnv, tmpDir)

			sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "12")
			if err := os.MkdirAll(sessionsDir, 0700); err != nil {
				t.Fatalf("failed to create sessions dir: %v", err)
			}
			sessionID := "44444444-4444-4444-4444-444444444444"
			path := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-"+sessionID+".jsonl")
			if err := os.WriteFile(path, []byte(tc.line), 0600); err != nil {
				t.Fatalf("failed to write rollout: %v", err)
			}

			gotID, gotPath, err := (Codex{}).FindSessionByID("44444444")
			if err != nil {
				t.Fatalf("FindSessionByID error = %v", err)
			}
			if gotID != sessionID {
				t.Errorf("id = %q, want %q", gotID, sessionID)
			}
			if gotPath != path {
				t.Errorf("path = %q, want %q", gotPath, path)
			}
		})
	}
}

func TestCodexExtractFirstUserMessageFromLines(t *testing.T) {
	lines := []string{
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>ignore me</environment_context>"}]}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"ignore me too"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"  Ship Codex support  "}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"second prompt"}}`,
	}

	got := Codex{}.ExtractFirstUserMessageFromLines(lines)
	if got != "Ship Codex support" {
		t.Fatalf("ExtractFirstUserMessageFromLines() = %q, want first event_msg user_message", got)
	}
}

func TestCodexExtractFirstUserMessageFromLinesSkipsEmptyAndNonUser(t *testing.T) {
	lines := []string{
		`not json`,
		`{"type":"session_meta","payload":{"id":"session-id"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"   "}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"assistant text"}}`,
	}

	got := Codex{}.ExtractFirstUserMessageFromLines(lines)
	if got != "" {
		t.Fatalf("ExtractFirstUserMessageFromLines() = %q, want empty", got)
	}
}

func TestCodexExtractFirstUserMessageFromLinesTruncates(t *testing.T) {
	message := strings.Repeat("a", types.MaxMetadataFieldLength/2+100)
	lines := []string{`{"type":"event_msg","payload":{"type":"user_message","message":"` + message + `"}}`}

	got := Codex{}.ExtractFirstUserMessageFromLines(lines)
	if len(got) != types.MaxMetadataFieldLength/2 {
		t.Fatalf("len(got) = %d, want %d", len(got), types.MaxMetadataFieldLength/2)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("truncated message should end with \"...\", got suffix %q", got[len(got)-5:])
	}
}

func TestCodexExtractFirstUserMessageFromLinesTruncatesAtUTF8Boundary(t *testing.T) {
	message := strings.Repeat("a", types.MaxMetadataFieldLength/2-1) + "é"
	lines := []string{`{"type":"event_msg","payload":{"type":"user_message","message":"` + message + `"}}`}

	got := Codex{}.ExtractFirstUserMessageFromLines(lines)
	if len(got) > types.MaxMetadataFieldLength/2 {
		t.Fatalf("len(got) = %d, want <= %d", len(got), types.MaxMetadataFieldLength/2)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("got invalid UTF-8 after truncation")
	}
	if strings.HasSuffix(got, "é") {
		t.Fatalf("expected partial multibyte rune to be omitted")
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("truncated message should end with \"...\", got suffix %q", got[len(got)-5:])
	}
}

// TestCodexReadSessionInfoParsesNestedSourceObject covers the real shape Codex
// v0.130.0 writes for spawned subagents: `source` is a nested object, not a
// string. Earlier struct typing (Source string) caused json.Unmarshal to fail
// and ReadSessionInfo silently returned an empty CodexSessionInfo, which then
// looked like a user-session and got skipped by provider descendant discovery.
// The flattening also has to fit the backend's 64-char `source` cap.
func TestCodexReadSessionInfoParsesNestedSourceObject(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("failed to create sessions dir: %v", err)
	}

	subagentID := "019e2ce8-8314-7560-a8c4-536edbb5e99a"
	rootID := "019e2ce8-2637-7db0-85c4-09ed1a293016"
	nestedSource := `"source":{"subagent":{"thread_spawn":{"parent_thread_id":"` + rootID + `","depth":1,"agent_nickname":"Turing","agent_role":"explorer"}}}`
	writeCodexRollout(t, sessionsDir, subagentID,
		nestedSource+`,"thread_source":"subagent","agent_nickname":"Turing","agent_role":"explorer","cwd":"/work"`)

	path := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-"+subagentID+".jsonl")
	info, err := Codex{}.ReadSessionInfo(path)
	if err != nil {
		t.Fatalf("ReadSessionInfo() error = %v", err)
	}
	if info.ThreadSource != "subagent" {
		t.Errorf("ThreadSource = %q, want %q", info.ThreadSource, "subagent")
	}
	if info.AgentNickname != "Turing" {
		t.Errorf("AgentNickname = %q, want %q", info.AgentNickname, "Turing")
	}
	if info.AgentRole != "explorer" {
		t.Errorf("AgentRole = %q, want %q", info.AgentRole, "explorer")
	}
	if info.IsUserSession() {
		t.Errorf("IsUserSession() = true; want false for a subagent rollout")
	}
	if info.Source != "subagent" {
		t.Errorf("Source = %q; want flattened top-level key %q", info.Source, "subagent")
	}
}

// TestCodexReadSessionInfoFlattensStringSource covers the legacy/user-session
// shape where `source` is a bare string ("cli"). Flattening passes it through
// unchanged.
func TestCodexReadSessionInfoFlattensStringSource(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("failed to create sessions dir: %v", err)
	}

	id := "55555555-5555-5555-5555-555555555555"
	writeCodexRollout(t, sessionsDir, id, `"source":"cli","thread_source":"user","cwd":"/work"`)

	path := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-"+id+".jsonl")
	info, err := Codex{}.ReadSessionInfo(path)
	if err != nil {
		t.Fatalf("ReadSessionInfo() error = %v", err)
	}
	if info.Source != "cli" {
		t.Errorf("Source = %q, want %q", info.Source, "cli")
	}
	if !info.IsUserSession() {
		t.Errorf("IsUserSession() = false; want true for user rollout")
	}
}

func TestFlattenCodexSource(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", ``, ""},
		{"string", `"cli"`, "cli"},
		{"object_subagent", `{"subagent":{"thread_spawn":{"depth":1}}}`, "subagent"},
		{"object_unknown_key", `{"some_future_variant":{}}`, "some_future_variant"},
		{"malformed", `not json`, ""},
		{"number", `42`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := flattenCodexSource([]byte(tc.in))
			if got != tc.want {
				t.Errorf("flattenCodexSource(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCodexMatchesProcess(t *testing.T) {
	p := Codex{}
	tests := []struct {
		name    string
		cmd     string
		matches bool
	}{
		{"bare binary", "codex", true},
		{"absolute path", "/usr/local/bin/codex", true},
		{"with args", "codex --foo bar", true},
		{"mixed case", "Codex", true},
		{"node wrapper", "node /opt/codex/bin/codex.js", true},
		{"word boundary path", "/usr/local/bin/codex-cli", true},

		{"substring only", "xcoder", false},
		{"vscode", "/Applications/Visual Studio Code.app/Contents/MacOS/Code", false},
		{"precodex", "precodex", false},
		{"codexsmith", "/usr/bin/codexsmith", false},
		{"embedded substring", "mycodexapp", false},
		{"empty", "", false},
		{"unrelated", "/bin/bash", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.MatchesProcess(tt.cmd); got != tt.matches {
				t.Fatalf("MatchesProcess(%q) = %v, want %v", tt.cmd, got, tt.matches)
			}
		})
	}
}

func writeCodexRollout(t *testing.T, dir, id, metaFields string) {
	t.Helper()
	path := filepath.Join(dir, "rollout-2026-05-12T18-06-53-"+id+".jsonl")
	line := `{"type":"session_meta","payload":{"id":"` + id + `",` + metaFields + `}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatalf("failed to write rollout: %v", err)
	}
}

func TestCodexWriteHookResponse(t *testing.T) {
	var buf bytes.Buffer
	if err := (Codex{}).WriteHookResponse(&buf, false, "starting"); err != nil {
		t.Fatalf("WriteHookResponse() error = %v", err)
	}
	var got types.CodexHookResponse
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("response not valid JSON: %v", err)
	}
	if !got.Continue {
		t.Error("Continue = false, want true")
	}
	if got.SuppressOutput {
		t.Error("SuppressOutput = true, want false")
	}
	if got.SystemMessage != "starting" {
		t.Errorf("SystemMessage = %q, want %q", got.SystemMessage, "starting")
	}
}

func TestCodexInstallSkillsInstallsBundledSkills(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	if err := InstallSkills(Codex{}); err != nil {
		t.Fatalf("InstallSkills(Codex) error = %v", err)
	}

	for _, skill := range []string{"retro"} {
		path := filepath.Join(tmpDir, "skills", skill, "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("expected Codex %s skill at %s: %v", skill, path, err)
		}
		if !strings.Contains(string(data), "name: "+skill) {
			t.Fatalf("Codex %s skill missing name metadata:\n%s", skill, data)
		}
	}
}

func TestCodexName(t *testing.T) {
	if got := (Codex{}).Name(); got != NameCodex {
		t.Fatalf("Name() = %q, want %q", got, NameCodex)
	}
}

func TestCodexParseSessionHook(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("failed to create sessions dir: %v", err)
	}
	id := "abcd1234-abcd-1234-abcd-1234abcd1234"
	rolloutPath := filepath.Join(sessionsDir, "rollout-2026-05-15T10-00-00-"+id+".jsonl")
	if err := os.WriteFile(rolloutPath, []byte(`{"type":"session_meta","payload":{"id":"`+id+`","thread_source":"user","cwd":"/work"}}`+"\n"), 0600); err != nil {
		t.Fatalf("failed to write rollout: %v", err)
	}

	// The payload carries a model; Codex deliberately leaves SessionStart.Model
	// unmapped (the backend length-validates metadata.model for every provider).
	payload := `{"session_id":"` + id + `","transcript_path":"` + rolloutPath + `","cwd":"/work/here","hook_event_name":"session_start","model":"gpt-5-codex"}`

	got, err := (Codex{}).ParseSessionHook(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("ParseSessionHook() error = %v", err)
	}
	want := SessionStart{ExternalID: id, TranscriptPath: rolloutPath, CWD: "/work/here"}
	if got != want {
		t.Errorf("ParseSessionHook() = %+v, want %+v (Model must stay unmapped)", got, want)
	}
}

func TestCodexParseSessionHookRejectsMissingOrInvalidPath(t *testing.T) {
	t.Setenv(CodexStateDirEnv, t.TempDir())
	id := "abcd1234-abcd-1234-abcd-1234abcd1234"
	for name, payload := range map[string]string{
		"missing transcript_path": `{"session_id":"` + id + `"}`,
		"path outside sessions":   `{"session_id":"` + id + `","transcript_path":"/etc/passwd"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := (Codex{}).ParseSessionHook(strings.NewReader(payload)); err == nil {
				t.Fatalf("ParseSessionHook must reject %s, got %+v", name, got)
			}
		})
	}
}

// TestCodexShouldSpawnForInput_ThreadSourceCoverage exercises every
// thread_source value the function might see, not just the
// user/subagent canonical pair. Without this, a future thread_source
// value (e.g. "memory_consolidation") could silently flip behavior
// because IsUserSession's "anything not 'user' is a sidechain"
// invariant has no negative-case regression test.
func TestCodexShouldSpawnForInput_ThreadSourceCoverage(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("failed to create sessions dir: %v", err)
	}

	// Each case gets a distinct UUID so rollouts don't collide.
	type rolloutCase struct {
		name       string
		id         string
		metaFields string // empty means no session_meta line at all
		want       bool
		missing    bool // if true, don't write the rollout
	}
	cases := []rolloutCase{
		{
			name:       "user session",
			id:         "aaaaaaaa-1111-1111-1111-111111111111",
			metaFields: `"thread_source":"user","cwd":"/work/user"`,
			want:       true,
		},
		{
			name:       "subagent rollout",
			id:         "bbbbbbbb-1111-1111-1111-111111111111",
			metaFields: `"thread_source":"subagent","cwd":"/work/agent","agent_role":"reviewer"`,
			want:       false,
		},
		{
			name:       "memory_consolidation rollout",
			id:         "cccccccc-1111-1111-1111-111111111111",
			metaFields: `"thread_source":"memory_consolidation","cwd":"/work/memory"`,
			want:       false,
		},
		{
			name:       "compaction rollout",
			id:         "dddddddd-1111-1111-1111-111111111111",
			metaFields: `"thread_source":"compaction","cwd":"/work/compact"`,
			want:       false,
		},
		{
			name:       "unknown future thread_source",
			id:         "eeeeeeee-1111-1111-1111-111111111111",
			metaFields: `"thread_source":"some_future_value","cwd":"/work/unknown"`,
			want:       false,
		},
		{
			name:       "empty thread_source treated as user",
			id:         "ffffffff-1111-1111-1111-111111111111",
			metaFields: `"cwd":"/work/empty"`, // no thread_source field
			want:       true,
		},
		{
			name:    "missing rollout file (spawn race)",
			id:      "99999999-1111-1111-1111-111111111111",
			missing: true,
			want:    true, // permissive: daemon re-validates on first sync
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-"+tt.id+".jsonl")
			if !tt.missing {
				writeCodexRollout(t, sessionsDir, tt.id, tt.metaFields)
			}
			in := SessionStart{
				ExternalID:     "abcd1234-abcd-1234-abcd-1234abcd1234",
				TranscriptPath: path,
			}
			if got := (Codex{}).ShouldSpawnForInput(in); got != tt.want {
				t.Fatalf("ShouldSpawnForInput(%s) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestCodexIsHooksInstalled(t *testing.T) {
	const confabSessionStart = "/usr/local/bin/confab hook session-start --provider codex"
	const confabPreToolUse = "/usr/local/bin/confab hook pre-tool-use --provider codex"
	const confabPostToolUse = "/usr/local/bin/confab hook post-tool-use --provider codex"
	const otherCommand = "/usr/bin/some-other-tool"

	// confabHooksTOML is the post-CF-492 install: all three confab hook
	// events present.
	confabHooksTOML := `[features]
hooks = true

[[hooks.SessionStart]]
matcher = "startup|resume|clear"
[[hooks.SessionStart.hooks]]
type = "command"
command = "` + confabSessionStart + `"
statusMessage = "Starting Confabulous Code sync"

[[hooks.PreToolUse]]
matcher = "Bash"
[[hooks.PreToolUse.hooks]]
type = "command"
command = "` + confabPreToolUse + `"
statusMessage = ""

[[hooks.PostToolUse]]
matcher = "Bash"
[[hooks.PostToolUse.hooks]]
type = "command"
command = "` + confabPostToolUse + `"
statusMessage = ""
`

	// preRenameHooksTOML is a full install written before the product
	// rename (kata y7wh): same commands, old status message. Detection keys
	// on commands, so it must still read as installed.
	preRenameHooksTOML := strings.Replace(confabHooksTOML,
		"Starting Confabulous Code sync", "Starting Confab sync", 1)

	// staleConfabHooksTOML is the pre-CF-492 install (SessionStart only).
	// IsHooksInstalled must report false so confab setup re-emits the
	// managed block and upgrades the user.
	staleConfabHooksTOML := `[features]
hooks = true

[[hooks.SessionStart]]
matcher = "startup|resume|clear"
[[hooks.SessionStart.hooks]]
type = "command"
command = "` + confabSessionStart + `"
statusMessage = "Starting Confab sync"
`

	otherHooksTOML := `[features]
hooks = true

[[hooks.SessionStart]]
matcher = "startup"
[[hooks.SessionStart.hooks]]
type = "command"
command = "` + otherCommand + `"
`

	tests := []struct {
		name    string
		content string // "" means file is absent
		want    bool
	}{
		{"missing config file", "", false},
		{"empty config", "# just a comment\n", false},
		{"all three confab events", confabHooksTOML, true},
		{"pre-rename install (old status message)", preRenameHooksTOML, true},
		{"stale install (SessionStart only)", staleConfabHooksTOML, false},
		{"non-confab SessionStart hook", otherHooksTOML, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv(CodexStateDirEnv, tmpDir)
			if tt.content != "" {
				if err := os.WriteFile(filepath.Join(tmpDir, "config.toml"), []byte(tt.content), 0600); err != nil {
					t.Fatalf("failed to write config: %v", err)
				}
			}
			got, err := (Codex{}).IsHooksInstalled()
			if err != nil {
				t.Fatalf("IsHooksInstalled() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("IsHooksInstalled() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCodexInstallHooksWritesToConfigPath verifies the Codex provider's
// InstallHooks/UninstallHooks delegation lands at the path resolved by
// ConfigPath(). The underlying TOML mutation is tested in
// pkg/hookconfig — this test guards the path-resolution + delegation
// seam at codex.go:333,342.
//
// Note: IsHooksInstalled() can't be used as a positive-check round-trip
// here because installation writes the actual test-binary path
// (`provider.test`) into config.toml, and isConfabCommand requires the
// basename to be exactly `confab`. The negative-side uninstall check is
// still meaningful: IsHooksInstalled() must return false after
// UninstallHooks regardless of the binary used to install.
func TestCodexInstallHooksWritesToConfigPath(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	wantPath := filepath.Join(tmpDir, "config.toml")
	gotPath, err := (Codex{}).InstallHooks()
	if err != nil {
		t.Fatalf("Codex.InstallHooks() error = %v", err)
	}
	if gotPath != wantPath {
		t.Errorf("Codex.InstallHooks() returned %q, want %q", gotPath, wantPath)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("config.toml not written at expected path: %v", err)
	}
	// Verify the SessionStart hook was written with the codex provider arg.
	// The binary path varies (it's the test binary), so just check the
	// trailing command shape.
	if !strings.Contains(string(data), "hook session-start --provider codex") {
		t.Errorf("config.toml missing confab SessionStart hook after InstallHooks; got:\n%s", data)
	}

	uninstallPath, err := (Codex{}).UninstallHooks()
	if err != nil {
		t.Fatalf("Codex.UninstallHooks() error = %v", err)
	}
	if uninstallPath != wantPath {
		t.Errorf("Codex.UninstallHooks() returned %q, want %q", uninstallPath, wantPath)
	}
	data, err = os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("config.toml gone after uninstall: %v", err)
	}
	if strings.Contains(string(data), "hook session-start --provider codex") {
		t.Errorf("config.toml still contains SessionStart hook after UninstallHooks; got:\n%s", data)
	}
}

// TestCodexRefreshHooksUpdatesOutdatedInstall guards the HookRefresher seam:
// an installed-but-outdated config reports outdated, RefreshHooks rewrites
// it at ConfigPath, and Codex-owned tables that sit between the old marker
// comments survive (kata cd4q).
func TestCodexRefreshHooksUpdatesOutdatedInstall(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)
	origBin := hookconfig.BinaryPath
	hookconfig.BinaryPath = func() (string, error) { return "/usr/local/bin/confab", nil }
	t.Cleanup(func() { hookconfig.BinaryPath = origBin })

	var refresher HookRefresher = Codex{}
	configPath := filepath.Join(tmpDir, "config.toml")
	outdated := `[features]
hooks = true

# >>> confab codex hooks >>>
[[hooks.SessionStart]]
matcher = "startup|resume|clear"
[[hooks.SessionStart.hooks]]
type = "command"
command = "/usr/local/bin/confab hook session-start --provider codex"
statusMessage = "Starting Confab sync"

[[hooks.PreToolUse]]
matcher = "Bash"
[[hooks.PreToolUse.hooks]]
type = "command"
command = "/usr/local/bin/confab hook pre-tool-use --provider codex"
statusMessage = ""

[[hooks.PostToolUse]]
matcher = "Bash"
[[hooks.PostToolUse.hooks]]
type = "command"
command = "/usr/local/bin/confab hook post-tool-use --provider codex"
statusMessage = ""

[desktop]
sidebar = true
# <<< confab codex hooks <<<
`
	if err := os.WriteFile(configPath, []byte(outdated), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	isOutdated, err := refresher.HooksOutdated()
	if err != nil || !isOutdated {
		t.Fatalf("HooksOutdated() = %v, %v; want true, nil", isOutdated, err)
	}
	gotPath, err := refresher.RefreshHooks()
	if err != nil {
		t.Fatalf("RefreshHooks() error = %v", err)
	}
	if gotPath != configPath {
		t.Errorf("RefreshHooks() returned %q, want %q", gotPath, configPath)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	content := string(data)
	for _, want := range []string{"[desktop]\nsidebar = true\n", `statusMessage = "Starting Confabulous Code sync"`, ":session_start:0:0"} {
		if !strings.Contains(content, want) {
			t.Errorf("refreshed config missing %q\n%s", want, content)
		}
	}
	for _, notWant := range []string{"confab codex hooks", "Starting Confab sync"} {
		if strings.Contains(content, notWant) {
			t.Errorf("refreshed config still contains %q\n%s", notWant, content)
		}
	}
	if isOutdated, err := refresher.HooksOutdated(); err != nil || isOutdated {
		t.Fatalf("HooksOutdated() after refresh = %v, %v; want false, nil", isOutdated, err)
	}
}

// TestCodexfindRolloutByIDHelper covers findRolloutByID. Unlike
// FindSessionByID, it accepts subagent rollouts as themselves and does NOT
// walk up to the root.
func TestCodexfindRolloutByIDHelper(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)

	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	userID := "aaaaaaaa-1111-1111-1111-111111111111"
	subagentID := "bbbbbbbb-2222-2222-2222-222222222222"
	writeCodexRollout(t, sessionsDir, userID, `"thread_source":"user","cwd":"/work/user"`)
	writeCodexRollout(t, sessionsDir, subagentID, `"thread_source":"subagent","cwd":"/work/agent"`)

	tests := []struct {
		name    string
		partial string
		wantID  string
		wantErr string
	}{
		{
			name:    "user session resolves",
			partial: userID,
			wantID:  userID,
		},
		{
			name:    "subagent rollout also resolves (no walk-up)",
			partial: subagentID,
			wantID:  subagentID,
		},
		{
			name:    "8-char prefix resolves to user",
			partial: "aaaaaaaa",
			wantID:  userID,
		},
		{
			name:    "8-char prefix resolves to subagent",
			partial: "bbbbbbbb",
			wantID:  subagentID,
		},
		{
			name:    "missing prefix errors",
			partial: "ffffffff",
			wantErr: "session not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotID, gotPath, err := (Codex{}).findRolloutByID(tt.partial)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("findRolloutByID(%q): got no error, want substring %q", tt.partial, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("findRolloutByID(%q): error = %q, want substring %q", tt.partial, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("findRolloutByID(%q): unexpected error: %v", tt.partial, err)
			}
			if gotID != tt.wantID {
				t.Errorf("findRolloutByID(%q): id = %q, want %q", tt.partial, gotID, tt.wantID)
			}
			if !strings.HasSuffix(gotPath, tt.wantID+".jsonl") {
				t.Errorf("findRolloutByID(%q): path = %q, want suffix %q.jsonl", tt.partial, gotPath, tt.wantID)
			}
		})
	}
}

// TestCodexDefaultCWD covers DefaultCWD (codex_discovery.go:375) which
// was 0% before. Wrong CWD = silently-uploaded sessions with no project
// directory information.
func TestCodexDefaultCWD(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(CodexStateDirEnv, tmpDir)
	sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	withCWD := "cccccccc-3333-3333-3333-333333333333"
	emptyCWD := "dddddddd-4444-4444-4444-444444444444"
	writeCodexRollout(t, sessionsDir, withCWD, `"thread_source":"user","cwd":"/work/from-meta"`)
	writeCodexRollout(t, sessionsDir, emptyCWD, `"thread_source":"user","cwd":""`)

	withCWDPath := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-"+withCWD+".jsonl")
	emptyCWDPath := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-"+emptyCWD+".jsonl")
	missingPath := filepath.Join(sessionsDir, "rollout-2026-05-12T18-06-53-99999999.jsonl")

	tests := []struct {
		name           string
		transcriptPath string
		want           string
	}{
		{
			name:           "session_meta.cwd populated returns that value",
			transcriptPath: withCWDPath,
			want:           "/work/from-meta",
		},
		{
			name:           "empty cwd falls back to filepath.Dir(transcriptPath)",
			transcriptPath: emptyCWDPath,
			want:           sessionsDir,
		},
		{
			name:           "unreadable rollout falls back to filepath.Dir",
			transcriptPath: missingPath,
			want:           sessionsDir,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Codex{}).DefaultCWD(tt.transcriptPath); got != tt.want {
				t.Errorf("DefaultCWD(%q) = %q, want %q", tt.transcriptPath, got, tt.want)
			}
		})
	}
}

func TestCodexFindRolloutByIDErrorsQuoteThePartialID(t *testing.T) {
	t.Run("missing sessions dir", func(t *testing.T) {
		t.Setenv(CodexStateDirEnv, t.TempDir())
		_, _, err := (Codex{}).FindSessionByID("abc")
		if err == nil || err.Error() != `session not found: "abc"` {
			t.Errorf("FindSessionByID error = %v, want session not found: \"abc\"", err)
		}
	})
	t.Run("ambiguous prefix", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv(CodexStateDirEnv, tmpDir)
		sessionsDir := filepath.Join(tmpDir, "sessions", "2026", "05", "15")
		if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		writeCodexRollout(t, sessionsDir, "aaaa1111-1111-1111-1111-111111111111", `"thread_source":"user"`)
		writeCodexRollout(t, sessionsDir, "aaaa2222-2222-2222-2222-222222222222", `"thread_source":"user"`)
		_, _, err := (Codex{}).FindSessionByID("aaaa")
		if err == nil || err.Error() != `ambiguous session ID "aaaa" matches 2 sessions` {
			t.Errorf("FindSessionByID error = %v, want ambiguous session ID \"aaaa\" matches 2 sessions", err)
		}
	})
}
