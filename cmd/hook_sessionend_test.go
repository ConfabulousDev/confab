// ABOUTME: Tests for the single provider-driven session-end handler (kata 3gdk):
// ABOUTME: per-provider stdout goldens and no fall-through to the claude-code daemon namespace.
package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// Hook stdout every provider must keep byte-identical on every path.
const (
	claudeSessionEndStdout = `{"continue":true,"stopReason":"","suppressOutput":false}` + "\n"
	cursorSessionEndStdout = "{}\n"
	codexSessionEndErrText = "session-end is not used for codex; daemons shut down via parent-process liveness. Remove any [[hooks.Stop]] entry that invokes this command from ~/.codex/config.toml"
)

// sessionEndEnv isolates HOME and every provider state dir under one temp dir.
// It returns the temp dir.
func sessionEndEnv(t *testing.T) string {
	t.Helper()
	tmpDir := setupSyncTestEnv(t)
	t.Setenv(provider.CursorStateDirEnv, filepath.Join(tmpDir, ".cursor"))
	t.Setenv(provider.CodexStateDirEnv, filepath.Join(tmpDir, ".codex"))
	t.Setenv(provider.OpenCodeDBEnv, filepath.Join(tmpDir, "no-such-opencode.db"))
	return tmpDir
}

// sessionEndPayload returns a valid session-end stdin payload for providerName
// and the transcript path it carries ("" for OpenCode and Codex).
func sessionEndPayload(t *testing.T, tmpDir, providerName, sessionID string) []byte {
	t.Helper()
	var m map[string]any
	switch providerName {
	case provider.NameClaudeCode:
		m = map[string]any{
			"session_id":      sessionID,
			"transcript_path": testTranscriptPath(tmpDir),
			"cwd":             tmpDir,
			"permission_mode": "default",
			"hook_event_name": "SessionEnd",
			"reason":          "exit",
		}
	case provider.NameCursor:
		m = map[string]any{
			"session_id":      sessionID,
			"transcript_path": filepath.Join(tmpDir, ".cursor", "projects", "ws", "agent-transcripts", sessionID, sessionID+".jsonl"),
			"hook_event_name": "sessionEnd",
			"reason":          "completed",
		}
	default:
		m = map[string]any{"session_id": sessionID, "cwd": ""}
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// runSessionEndAs runs the session-end handler with --provider providerName
// and returns its stdout and error.
func runSessionEndAs(t *testing.T, providerName string, in []byte) (string, error) {
	t.Helper()
	orig := hookProviderName
	hookProviderName = providerName
	defer func() { hookProviderName = orig }()
	var out bytes.Buffer
	err := sessionEndFromReader(bytes.NewReader(in), &out)
	return out.String(), err
}

// TestSessionEnd_StdoutGoldenPerProvider: hook stdout is byte-identical per
// provider on the no-daemon, stale-state, malformed-input and invalid-path
// paths, and only Codex fails the hook.
func TestSessionEnd_StdoutGoldenPerProvider(t *testing.T) {
	wantStdout := map[string]string{
		provider.NameClaudeCode: claudeSessionEndStdout,
		provider.NameCursor:     cursorSessionEndStdout,
		provider.NameOpencode:   "",
		provider.NameCodex:      "",
	}
	type input struct {
		name string
		in   func(t *testing.T, tmpDir, p string) []byte
	}
	inputs := []input{
		{"valid, no daemon", func(t *testing.T, tmpDir, p string) []byte {
			return sessionEndPayload(t, tmpDir, p, "golden-none-1234")
		}},
		{"valid, stale state", func(t *testing.T, tmpDir, p string) []byte {
			st := daemon.NewStateForProvider(p, "golden-stale-1234", "", tmpDir, 0)
			st.PID = 999999
			if err := st.Save(); err != nil {
				t.Fatalf("save stale state: %v", err)
			}
			return sessionEndPayload(t, tmpDir, p, "golden-stale-1234")
		}},
		{"malformed JSON", func(*testing.T, string, string) []byte { return []byte("not valid json") }},
		{"invalid transcript_path", func(*testing.T, string, string) []byte {
			return []byte(`{"session_id":"golden-bad-1234","transcript_path":"/etc/passwd","hook_event_name":"SessionEnd"}`)
		}},
	}
	for _, p := range []string{provider.NameClaudeCode, provider.NameCursor, provider.NameOpencode, provider.NameCodex} {
		for _, in := range inputs {
			t.Run(p+"/"+in.name, func(t *testing.T) {
				tmpDir := sessionEndEnv(t)
				stdout, err := runSessionEndAs(t, p, in.in(t, tmpDir, p))
				if stdout != wantStdout[p] {
					t.Errorf("stdout = %q, want %q", stdout, wantStdout[p])
				}
				if p == provider.NameCodex {
					if err == nil || err.Error() != codexSessionEndErrText {
						t.Errorf("codex error = %v, want %q", err, codexSessionEndErrText)
					}
					if !errors.Is(err, provider.ErrSessionEndNotUsed) {
						t.Errorf("codex error must wrap provider.ErrSessionEndNotUsed, got %v", err)
					}
					return
				}
				if err != nil {
					t.Errorf("session-end must exit 0 for %s, got %v", p, err)
				}
			})
		}
	}
}

// startSleeper starts a harmless child process to play a running daemon and
// returns it plus a channel closed when it exits.
func startSleeper(t *testing.T) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleeper: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	return cmd, done
}

// seedRunningDaemon saves a running-daemon state under providerName whose
// PID is a fresh sleeper, and returns the state plus the sleeper's done chan.
func seedRunningDaemon(t *testing.T, providerName, sessionID, cwd string) (*daemon.State, <-chan struct{}) {
	t.Helper()
	sleeper, done := startSleeper(t)
	st := daemon.NewStateForProvider(providerName, sessionID, "", cwd, 0)
	st.PID = sleeper.Process.Pid
	if err := st.Save(); err != nil {
		t.Fatalf("save %s state: %v", providerName, err)
	}
	return st, done
}

// TestSessionEnd_StopsDaemonUnderOwnProviderOnly: every provider that uses
// session-end stops the daemon in its own namespace. A claude-code daemon
// with the same session id is a decoy that must stay untouched: no provider
// falls through to the claude-code namespace.
func TestSessionEnd_StopsDaemonUnderOwnProviderOnly(t *testing.T) {
	for _, p := range []string{provider.NameClaudeCode, provider.NameCursor, provider.NameOpencode} {
		t.Run(p, func(t *testing.T) {
			tmpDir := sessionEndEnv(t)
			const sessionID = "own-ns-1234-1234-123456789abc"
			target, targetDone := seedRunningDaemon(t, p, sessionID, tmpDir)

			var decoy *daemon.State
			var decoyDone <-chan struct{}
			if p != provider.NameClaudeCode {
				decoy, decoyDone = seedRunningDaemon(t, provider.NameClaudeCode, sessionID, tmpDir)
			}

			if _, err := runSessionEndAs(t, p, sessionEndPayload(t, tmpDir, p, sessionID)); err != nil {
				t.Fatalf("session-end: %v", err)
			}

			select {
			case <-targetDone:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s daemon was not signalled to stop", p)
			}

			_, statErr := os.Stat(target.InboxPath)
			if p == provider.NameOpencode {
				if statErr == nil {
					t.Error("OpenCode session-end must write no inbox event")
				}
			} else if statErr != nil {
				t.Errorf("session_end inbox event missing under the %s namespace: %v", p, statErr)
			}

			if decoy != nil {
				if _, err := os.Stat(decoy.InboxPath); err == nil {
					t.Error("session-end wrote an inbox event for the claude-code decoy daemon")
				}
				select {
				case <-decoyDone:
					t.Error("session-end signalled the claude-code decoy daemon")
				case <-time.After(300 * time.Millisecond):
				}
			}
		})
	}
}

// TestSessionEnd_InboxCarriesProviderEvent: the inbox event the hook writes
// carries the provider-normalized session_end payload (Cursor: empty
// cwd/permission_mode, hook_event_name "SessionEnd", reason forwarded).
func TestSessionEnd_InboxCarriesProviderEvent(t *testing.T) {
	cases := map[string]string{
		provider.NameClaudeCode: `"hook_input":{"session_id":"inbox-1234-1234-123456789abc","transcript_path":"%T","cwd":"%C","permission_mode":"default","hook_event_name":"SessionEnd","reason":"exit"}}`,
		provider.NameCursor:     `"hook_input":{"session_id":"inbox-1234-1234-123456789abc","transcript_path":"%T","cwd":"","permission_mode":"","hook_event_name":"SessionEnd","reason":"completed"}}`,
	}
	for p, wantTail := range cases {
		t.Run(p, func(t *testing.T) {
			tmpDir := sessionEndEnv(t)
			const sessionID = "inbox-1234-1234-123456789abc"
			target, targetDone := seedRunningDaemon(t, p, sessionID, tmpDir)
			payload := sessionEndPayload(t, tmpDir, p, sessionID)
			var in struct {
				TranscriptPath string `json:"transcript_path"`
			}
			if err := json.Unmarshal(payload, &in); err != nil {
				t.Fatal(err)
			}

			if _, err := runSessionEndAs(t, p, payload); err != nil {
				t.Fatalf("session-end: %v", err)
			}
			<-targetDone

			data, err := os.ReadFile(target.InboxPath)
			if err != nil {
				t.Fatalf("read inbox: %v", err)
			}
			want := strings.NewReplacer("%T", in.TranscriptPath, "%C", tmpDir).Replace(wantTail) + "\n"
			if !strings.HasPrefix(string(data), `{"type":"session_end","timestamp":"`) || !strings.HasSuffix(string(data), want) {
				t.Errorf("inbox line = %s, want suffix %s", data, want)
			}
		})
	}
}

// TestSessionEnd_UnregisteredProviderFailsWithoutStopping: an unknown
// --provider is an error with empty stdout and never reaches the
// claude-code namespace.
func TestSessionEnd_UnregisteredProviderFailsWithoutStopping(t *testing.T) {
	tmpDir := sessionEndEnv(t)
	const sessionID = "unknown-1234-1234-123456789abc"
	decoy, decoyDone := seedRunningDaemon(t, provider.NameClaudeCode, sessionID, tmpDir)

	stdout, err := runSessionEndAs(t, "pi", sessionEndPayload(t, tmpDir, provider.NameClaudeCode, sessionID))
	if err == nil {
		t.Fatal("unregistered provider must fail the hook")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if _, err := os.Stat(decoy.InboxPath); err == nil {
		t.Error("unregistered provider wrote an inbox event for the claude-code daemon")
	}
	select {
	case <-decoyDone:
		t.Error("unregistered provider signalled the claude-code daemon")
	case <-time.After(300 * time.Millisecond):
	}
}
