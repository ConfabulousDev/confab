package hookconfig

import (
	"os"
	"path/filepath"
	"testing"
)

// Uninstall with nothing confab-owned present must be a true no-op (kata 2n1f):
// no backup, no rewrite. The Claude equivalents are in claude_ownership_test.go.

func TestCursorUninstallWithNoConfabEntriesWritesNoBackup(t *testing.T) {
	dir := t.TempDir()
	hooksPath := filepath.Join(dir, "hooks.json")
	original := []byte(`{"version": 1, "hooks": {"sessionStart": [{"command": "echo hi", "type": "command"}], "stop": []}}`)
	if err := os.WriteFile(hooksPath, original, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := UninstallCursorHooks(hooksPath); err != nil {
		t.Fatalf("UninstallCursorHooks: %v", err)
	}
	got, _ := os.ReadFile(hooksPath)
	if string(got) != string(original) {
		t.Errorf("hooks.json must be byte-identical\nwant: %s\ngot:  %s", original, got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("no backup may be written when nothing is removed; dir has %d entries", len(entries))
	}
}

func TestCursorUninstallStillRemovesConfabEntries(t *testing.T) {
	hooksPath := filepath.Join(t.TempDir(), "hooks.json")
	if _, err := InstallCursorHooks(hooksPath); err != nil {
		t.Fatal(err)
	}
	if _, err := UninstallCursorHooks(hooksPath); err != nil {
		t.Fatal(err)
	}
	if ok, _ := IsCursorHooksInstalled(hooksPath); ok {
		t.Error("confab entries must be removed")
	}
	f := readCursorHooks(t, hooksPath)
	if hasConfabHookCommand(f, cursorSessionStartEvent) {
		t.Error("sessionStart still carries a confab command")
	}
}
