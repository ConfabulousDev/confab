package cmd

import (
	"encoding/json"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/provider"
)

// The --bg-daemon launch JSON is the one cross-binary contract in the spawn
// path: AutoUpdateIfNeeded can replace the binary mid-session, so an older
// hook may spawn a newer daemon (and, after a downgrade, the reverse). These
// tests pin the key names and omitempty behaviour (kata sw2j).

// legacyDaemonLaunchInput is a frozen copy of the pre-sw2j daemonLaunchInput
// shape: eight flat, tagged fields. Never edit it to match the live struct.
type legacyDaemonLaunchInput struct {
	Provider        string `json:"provider"`
	ExternalID      string `json:"external_id"`
	TranscriptPath  string `json:"transcript_path"`
	CWD             string `json:"cwd"`
	ParentPID       int    `json:"parent_pid,omitempty"`
	SessionParentID string `json:"session_parent_id,omitempty"`
	ConfigDir       string `json:"config_dir,omitempty"`
	Model           string `json:"model,omitempty"`
}

// legacyLaunchBlob is what a pre-sw2j hook binary encodes for a fully
// populated launch, in its original key order.
const legacyLaunchBlob = `{"provider":"cursor","external_id":"ext-1","transcript_path":"/t/ext-1.jsonl","cwd":"/work","parent_pid":4242,"session_parent_id":"ses_parent","config_dir":"/cfg","model":"model-x"}`

func fullLaunch() daemonLaunchInput {
	return daemonLaunchInput{
		Provider: "cursor",
		SessionStart: provider.SessionStart{
			ExternalID:      "ext-1",
			TranscriptPath:  "/t/ext-1.jsonl",
			CWD:             "/work",
			ParentPID:       4242,
			SessionParentID: "ses_parent",
			Model:           "model-x",
		},
		ConfigDir: "/cfg",
	}
}

func TestLaunchJSONEncodesTheSameEightKeys(t *testing.T) {
	got, err := json.Marshal(fullLaunch())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// Same eight keys as before sw2j; only model now precedes config_dir,
	// which encoding/json ignores on decode.
	const want = `{"provider":"cursor","external_id":"ext-1","transcript_path":"/t/ext-1.jsonl","cwd":"/work","parent_pid":4242,"session_parent_id":"ses_parent","model":"model-x","config_dir":"/cfg"}`
	if string(got) != want {
		t.Errorf("launch JSON =\n  %s\nwant\n  %s", got, want)
	}
}

func TestLaunchJSONOldHookDecodesIntoNewDaemon(t *testing.T) {
	var got daemonLaunchInput
	if err := json.Unmarshal([]byte(legacyLaunchBlob), &got); err != nil {
		t.Fatalf("new daemon must decode a pre-sw2j launch blob: %v", err)
	}
	if got != fullLaunch() {
		t.Errorf("decoded legacy blob = %+v, want %+v", got, fullLaunch())
	}
}

func TestLaunchJSONNewHookDecodesIntoOldDaemon(t *testing.T) {
	b, err := json.Marshal(fullLaunch())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got legacyDaemonLaunchInput
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("old daemon must decode a new launch blob: %v", err)
	}
	var want legacyDaemonLaunchInput
	if err := json.Unmarshal([]byte(legacyLaunchBlob), &want); err != nil {
		t.Fatalf("unmarshal legacy blob: %v", err)
	}
	if got != want {
		t.Errorf("old daemon decoded %+v, want %+v (a field was dropped or renamed)", got, want)
	}
}

func TestLaunchJSONMinimalLaunchOmitsOptionalKeys(t *testing.T) {
	launch := daemonLaunchInput{
		Provider: provider.NameClaudeCode,
		SessionStart: provider.SessionStart{
			ExternalID:     "ext-2",
			TranscriptPath: "/t/ext-2.jsonl",
			CWD:            "/work",
		},
	}
	got, err := json.Marshal(launch)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	const want = `{"provider":"claude-code","external_id":"ext-2","transcript_path":"/t/ext-2.jsonl","cwd":"/work"}`
	if string(got) != want {
		t.Errorf("minimal launch JSON = %s, want %s (parent_pid, session_parent_id, model, config_dir must be omitted when empty)", got, want)
	}

	// Empty transcript_path and cwd are still emitted (OpenCode roots), as before.
	got, err = json.Marshal(daemonLaunchInput{Provider: provider.NameOpencode, SessionStart: provider.SessionStart{ExternalID: "ses_x"}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	const wantOC = `{"provider":"opencode","external_id":"ses_x","transcript_path":"","cwd":""}`
	if string(got) != wantOC {
		t.Errorf("OpenCode launch JSON = %s, want %s", got, wantOC)
	}
}
