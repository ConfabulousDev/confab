package provider

import "testing"

func TestOpencodeShouldSpawnRootSession(t *testing.T) {
	if !(Opencode{}).ShouldSpawnForInput(SessionStart{ExternalID: "ses_root"}) {
		t.Error("root session (no parent id) must spawn a daemon")
	}
}

func TestOpencodeShouldSpawnSuppressesSubagent(t *testing.T) {
	if (Opencode{}).ShouldSpawnForInput(SessionStart{ExternalID: "ses_child", SessionParentID: "ses_root"}) {
		t.Error("subagent session (parent id set) must be suppressed")
	}
}
