// ABOUTME: Tests for Provider.ParseSessionEnd across all four providers (kata
// ABOUTME: 3gdk): strict transcript validation, the session_end event shape, and Codex's rejection.
package provider

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// codexSessionEndErrText is the exact error text `confab hook session-end
// --provider codex` has always printed. It is user-visible (cobra prints it
// on stderr), so it must stay byte-identical.
const codexSessionEndErrText = "session-end is not used for codex; daemons shut down via parent-process liveness. Remove any [[hooks.Stop]] entry that invokes this command from ~/.codex/config.toml"

func TestClaudeCodeParseSessionEnd_CopiesAllSixFields(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(ClaudeStateDirEnv, tmpDir)
	transcript := filepath.Join(tmpDir, "projects", "demo", "sess-1.jsonl")
	payload := `{"session_id":"sess-1","transcript_path":"` + transcript +
		`","cwd":"/work","permission_mode":"default","hook_event_name":"SessionEnd","reason":"exit"}`

	got, err := (ClaudeCode{}).ParseSessionEnd(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("ParseSessionEnd: %v", err)
	}
	if got.ExternalID != "sess-1" {
		t.Errorf("ExternalID = %q, want sess-1", got.ExternalID)
	}
	want := SessionEndEvent{
		SessionID:      "sess-1",
		TranscriptPath: transcript,
		CWD:            "/work",
		PermissionMode: "default",
		HookEventName:  "SessionEnd",
		Reason:         "exit",
	}
	if got.Event == nil || *got.Event != want {
		t.Errorf("Event = %+v, want %+v", got.Event, want)
	}
}

func TestClaudeCodeParseSessionEnd_AcceptsBoundConfigDir(t *testing.T) {
	bound, unbound, _ := setupBoundClaudeDirs(t)
	payload := func(dir string) *strings.Reader {
		return strings.NewReader(`{"session_id":"` + boundTestSessionID + `","transcript_path":"` +
			boundTranscript(dir, "enc") + `","hook_event_name":"SessionEnd","reason":"exit"}`)
	}
	got, err := (ClaudeCode{}).ParseSessionEnd(payload(bound))
	if err != nil {
		t.Fatalf("bound dir session-end must be accepted, got %v", err)
	}
	if got.ExternalID != boundTestSessionID {
		t.Errorf("ExternalID = %q, want %q", got.ExternalID, boundTestSessionID)
	}
	if _, err := (ClaudeCode{}).ParseSessionEnd(payload(unbound)); err == nil {
		t.Error("unbound dir session-end must be rejected")
	}
}

func TestClaudeCodeParseSessionEnd_RejectsInvalidInput(t *testing.T) {
	t.Setenv(ClaudeStateDirEnv, t.TempDir())
	cases := map[string]string{
		"malformed JSON":          "not json",
		"missing transcript_path": `{"session_id":"abc"}`,
		"path outside projects":   `{"session_id":"abc","transcript_path":"/etc/passwd"}`,
		"missing session_id":      `{"transcript_path":"/x/projects/p/a.jsonl"}`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := (ClaudeCode{}).ParseSessionEnd(strings.NewReader(in))
			if err == nil {
				t.Fatal("ParseSessionEnd must reject this input")
			}
			if errors.Is(err, ErrSessionEndNotUsed) {
				t.Errorf("a bad-input error must not be ErrSessionEndNotUsed: %v", err)
			}
		})
	}
}

func TestCursorParseSessionEnd_NormalizesEventShape(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(CursorStateDirEnv, dir)
	transcript := filepath.Join(dir, "projects", "ws", "agent-transcripts", "cur-1", "cur-1.jsonl")
	// Cursor sends hook_event_name "sessionEnd" plus Cursor-only extras
	// (user_email, final_status) that must not reach the backend.
	payload := `{"session_id":"cur-1","transcript_path":"` + transcript +
		`","hook_event_name":"sessionEnd","reason":"window_close","final_status":"window_close","user_email":"a@b.c","cwd":"/ignored"}`

	got, err := (Cursor{}).ParseSessionEnd(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("ParseSessionEnd: %v", err)
	}
	if got.ExternalID != "cur-1" {
		t.Errorf("ExternalID = %q, want cur-1", got.ExternalID)
	}
	want := SessionEndEvent{
		SessionID:      "cur-1",
		TranscriptPath: transcript,
		HookEventName:  "SessionEnd",
		Reason:         "window_close",
	}
	if got.Event == nil || *got.Event != want {
		t.Errorf("Event = %+v, want %+v (empty cwd/permission_mode, hook_event_name SessionEnd)", got.Event, want)
	}
}

func TestCursorParseSessionEnd_StrictTranscriptPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(CursorStateDirEnv, dir)
	cases := map[string]string{
		"null transcript_path":  `{"session_id":"cur-1","transcript_path":null,"workspace_roots":["/w"]}`,
		"path outside projects": `{"session_id":"cur-1","transcript_path":"/etc/passwd"}`,
		"malformed JSON":        "{",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := (Cursor{}).ParseSessionEnd(strings.NewReader(in))
			if err == nil {
				t.Fatal("Cursor session-end must reject this input (no path derivation)")
			}
			if errors.Is(err, ErrSessionEndNotUsed) {
				t.Errorf("a bad-input error must not be ErrSessionEndNotUsed: %v", err)
			}
		})
	}
}

func TestOpencodeParseSessionEnd_NoEventAndNoDBAccess(t *testing.T) {
	// A nonexistent DB path proves session-end never needs the SQLite DB.
	t.Setenv(OpenCodeDBEnv, filepath.Join(t.TempDir(), "should-not-be-read.db"))
	got, err := (Opencode{}).ParseSessionEnd(strings.NewReader(`{"session_id":"ses_abc123","cwd":""}`))
	if err != nil {
		t.Fatalf("ParseSessionEnd: %v", err)
	}
	if got.ExternalID != "ses_abc123" {
		t.Errorf("ExternalID = %q, want ses_abc123", got.ExternalID)
	}
	if got.Event != nil {
		t.Errorf("OpenCode must send no session_end event, got %+v", got.Event)
	}
}

func TestOpencodeParseSessionEnd_RejectsBadSessionID(t *testing.T) {
	for name, in := range map[string]string{
		"missing session_id": `{"cwd":"/w"}`,
		"unsafe session_id":  `{"session_id":"../escape"}`,
		"malformed JSON":     "nope",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := (Opencode{}).ParseSessionEnd(strings.NewReader(in)); err == nil {
				t.Fatal("ParseSessionEnd must reject this input")
			}
		})
	}
}

func TestCodexParseSessionEnd_ReturnsExactErrorWithoutReading(t *testing.T) {
	r := strings.NewReader(`{"session_id":"x"}`)
	got, err := (Codex{}).ParseSessionEnd(r)
	if err == nil {
		t.Fatal("Codex session-end must be rejected")
	}
	if !errors.Is(err, ErrSessionEndNotUsed) {
		t.Errorf("Codex error must wrap ErrSessionEndNotUsed, got %v", err)
	}
	if err.Error() != codexSessionEndErrText {
		t.Errorf("error text = %q, want %q", err.Error(), codexSessionEndErrText)
	}
	if got != (SessionEnd{}) {
		t.Errorf("SessionEnd = %+v, want zero value", got)
	}
	if r.Len() != len(`{"session_id":"x"}`) {
		t.Errorf("Codex must not consume stdin, %d bytes left", r.Len())
	}
}
