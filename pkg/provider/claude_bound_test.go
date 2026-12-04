// ABOUTME: Tests that Claude's transcript_path guard accepts transcripts under a
// ABOUTME: bound --config-dir (kata hpec bindings) and still rejects everything else.
package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
)

const boundTestSessionID = "11111111-2222-3333-4444-555555555555"

// setupBoundClaudeDirs isolates the confab config and the default Claude dir,
// and creates a bound and an unbound custom config dir, both outside the
// default dir and outside CONFAB_CLAUDE_DIR. It returns (bound, unbound, root).
func setupBoundClaudeDirs(t *testing.T) (bound, unbound, root string) {
	t.Helper()
	root = t.TempDir()
	t.Setenv(ClaudeStateDirEnv, filepath.Join(root, "default-claude"))
	t.Setenv("CONFAB_CONFIG_PATH", filepath.Join(root, "confab", "config.json"))
	bound = filepath.Join(root, "bound-claude")
	unbound = filepath.Join(root, "unbound-claude")
	for _, dir := range []string{bound, unbound} {
		if err := mkdirAll(filepath.Join(dir, "projects")); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	if err := config.SetBindingCredentials(BindingFor(NameClaudeCode, bound), "https://b1.example", "cfb_test_abcdefghijklmnopqrstuvwxyz"); err != nil {
		t.Fatalf("SetBindingCredentials: %v", err)
	}
	return bound, unbound, root
}

func boundTranscript(configDir, project string) string {
	return filepath.Join(configDir, "projects", project, boundTestSessionID+".jsonl")
}

// TestClaudeCodeValidateTranscriptPath_AcceptsBoundConfigDir: a transcript
// under <C>/projects for a bound claude-code dir C is accepted, whether or not
// its project dir exists yet.
func TestClaudeCodeValidateTranscriptPath_AcceptsBoundConfigDir(t *testing.T) {
	bound, _, _ := setupBoundClaudeDirs(t)
	p := ClaudeCode{}

	existing := boundTranscript(bound, "existing-project")
	if err := mkdirAll(filepath.Dir(existing)); err != nil {
		t.Fatal(err)
	}
	if err := p.ValidateTranscriptPath(existing); err != nil {
		t.Errorf("bound dir, existing project: must be accepted, got %v", err)
	}
	if err := p.ValidateTranscriptPath(boundTranscript(bound, "fresh-project")); err != nil {
		t.Errorf("bound dir, project dir not created yet: must be accepted, got %v", err)
	}
}

// TestClaudeCodeValidateTranscriptPath_AcceptsSymlinkedBoundConfigDir: the
// hook may name the bound dir through a symlink; it matches the canonical
// binding key the same way the runtime binding lookup does.
func TestClaudeCodeValidateTranscriptPath_AcceptsSymlinkedBoundConfigDir(t *testing.T) {
	bound, _, root := setupBoundClaudeDirs(t)
	alias := filepath.Join(root, "alias-claude")
	if err := os.Symlink(bound, alias); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := (ClaudeCode{}).ValidateTranscriptPath(boundTranscript(alias, "fresh-project")); err != nil {
		t.Errorf("symlinked alias of a bound dir: must be accepted, got %v", err)
	}
}

// TestClaudeCodeValidateTranscriptPath_RejectsUnboundConfigDir: a custom dir
// with no binding is still rejected.
func TestClaudeCodeValidateTranscriptPath_RejectsUnboundConfigDir(t *testing.T) {
	_, unbound, _ := setupBoundClaudeDirs(t)
	err := (ClaudeCode{}).ValidateTranscriptPath(boundTranscript(unbound, "project"))
	if err == nil || !strings.Contains(err.Error(), "must be under Claude projects directory") {
		t.Errorf("unbound custom dir: must be rejected with the projects-dir error, got %v", err)
	}
}

// TestClaudeCodeValidateTranscriptPath_BoundDirKeepsGuards: binding a dir
// widens the allowed roots only to its projects/ layout; traversal, symlink
// escapes, and other paths under the bound dir stay rejected.
func TestClaudeCodeValidateTranscriptPath_BoundDirKeepsGuards(t *testing.T) {
	bound, _, root := setupBoundClaudeDirs(t)
	p := ClaudeCode{}

	// Raw ".." built by concatenation so filepath.Join can't normalize it.
	traversal := filepath.Join(bound, "projects") + "/../../unbound-claude/projects/p/" + boundTestSessionID + ".jsonl"
	if err := p.ValidateTranscriptPath(traversal); err == nil {
		t.Errorf("'..' path into a bound dir: must be rejected, got %v", err)
	}

	outside := filepath.Join(root, "outside")
	if err := mkdirAll(outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(bound, "projects", "link-out")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := p.ValidateTranscriptPath(boundTranscript(bound, "link-out")); err == nil {
		t.Error("symlink escape out of a bound projects dir: must be rejected")
	}

	notProjects := filepath.Join(bound, "todos", "p", boundTestSessionID+".jsonl")
	if err := p.ValidateTranscriptPath(notProjects); err == nil {
		t.Error("path under a bound dir but outside its projects/: must be rejected")
	}

	if err := p.ValidateTranscriptPath("relative/projects/p/" + boundTestSessionID + ".jsonl"); err == nil {
		t.Error("relative path: must be rejected")
	}
}

// TestClaudeCodeValidateTranscriptPath_BoundDirConfigErrorFailsClosed: when
// the confab config can't be read, only the default roots are allowed.
func TestClaudeCodeValidateTranscriptPath_BoundDirConfigErrorFailsClosed(t *testing.T) {
	bound, _, root := setupBoundClaudeDirs(t)
	if err := os.WriteFile(filepath.Join(root, "confab", "config.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (ClaudeCode{}).ValidateTranscriptPath(boundTranscript(bound, "project")); err == nil {
		t.Error("unreadable config: a bound-dir transcript must be rejected (fail closed)")
	}
	defaultTranscript := boundTranscript(filepath.Join(root, "default-claude"), "project")
	if err := (ClaudeCode{}).ValidateTranscriptPath(defaultTranscript); err != nil {
		t.Errorf("unreadable config: the default dir must still be accepted, got %v", err)
	}
}

// TestClaudeCodeReadSessionHookInput_BoundConfigDir: SessionStart and
// SessionEnd payloads (both read through ReadSessionHookInput) from a bound
// dir are accepted; an unbound dir yields the original error.
func TestClaudeCodeReadSessionHookInput_BoundConfigDir(t *testing.T) {
	bound, unbound, _ := setupBoundClaudeDirs(t)
	payload := func(dir string) *strings.Reader {
		return strings.NewReader(`{"session_id":"` + boundTestSessionID + `","transcript_path":"` +
			boundTranscript(dir, "enc") + `","hook_event_name":"SessionEnd","reason":"exit"}`)
	}

	in, err := ClaudeCode{}.ReadSessionHookInput(payload(bound))
	if err != nil {
		t.Fatalf("bound dir payload: must be accepted, got %v", err)
	}
	if in.TranscriptPath != boundTranscript(bound, "enc") {
		t.Errorf("transcript_path = %q, want it passed through unchanged", in.TranscriptPath)
	}

	if _, err := (ClaudeCode{}).ReadSessionHookInput(payload(unbound)); err == nil ||
		!strings.Contains(err.Error(), "invalid transcript_path: must be under Claude projects directory") {
		t.Errorf("unbound dir payload: want the invalid transcript_path error, got %v", err)
	}
}
