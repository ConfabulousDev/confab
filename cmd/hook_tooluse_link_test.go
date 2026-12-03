package cmd

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/types"
)

// prCreateCmd is the GitHub PR-create command line, kept in one place so the
// tests below read as prose.
const prCreateCmd = "gh pr create"

func TestClassifyLinkCommand(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    linkKind
	}{
		{"empty", "", linkNone},
		{"unrelated", "ls -la", linkNone},
		{"push alone is not a pre-tool-use link", "git push origin main", linkNone},
		{"commit", `git commit -m "fix"`, linkCommit},
		{"commit with -C", `git -C /repo commit -m "fix"`, linkCommit},
		{"pr create", prCreateCmd + ` --title "x"`, linkPR},
		{"pr create with -R", `gh -R owner/repo pr create --title x`, linkPR},
		{"commit message mentioning pr create is a commit", `git commit -m "docs: how to run ` + prCreateCmd + `"`, linkCommit},
		{"pr body mentioning git commit is a pr", prCreateCmd + ` --body "then git commit again"`, linkPR},
		{"commit then pr create: earlier match wins", `git commit -m x && ` + prCreateCmd + ` --title y`, linkCommit},
		{"push then pr create is a pr", `git push -u origin feat && ` + prCreateCmd + ` --title y`, linkPR},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyLinkCommand(tt.command); got != tt.want {
				t.Errorf("classifyLinkCommand(%q) = %v, want %v", tt.command, got, tt.want)
			}
		})
	}
}

func TestCommandContainsConfabLink(t *testing.T) {
	sessionURL := testBackendURL + "/sessions/abc123"
	tests := []struct {
		name       string
		command    string
		sessionURL string
		want       bool
	}{
		{"session URL in commit", `git commit -m "Fix\n\nConfab-Link: ` + sessionURL + `"`, sessionURL, true},
		{"session URL in PR body", prCreateCmd + ` --body "📝 [Confab link](` + sessionURL + `)"`, sessionURL, true},
		{"session URL in heredoc", "git commit -m \"$(cat <<'EOF'\nFix bug\n\nConfab-Link: " + sessionURL + "\nEOF\n)\"", sessionURL, true},
		{"certification marker", prCreateCmd + ` --body-file b.md  # confab-linked-a3f9`, sessionURL, true},
		{"no link", `git commit -m "Fix bug"`, sessionURL, false},
		{"other session's URL", `git commit -m "Confab-Link: ` + testBackendURL + `/sessions/xyz789"`, sessionURL, false},
		{"empty session URL never matches by itself", `git commit -m "Fix bug"`, "", false},
		{"empty session URL still honours the marker", `git commit -F m.txt # confab-linked-0f0f`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commandContainsConfabLink(tt.command, tt.sessionURL); got != tt.want {
				t.Errorf("commandContainsConfabLink(%q, %q) = %v, want %v", tt.command, tt.sessionURL, got, tt.want)
			}
		})
	}
}

// configureClaudeLinkTestEnv sets a temp HOME, a default config pointing at
// the test backend, and --provider=claude-code, and saves daemon state that
// maps sessionID to confabSessionID.
func configureClaudeLinkTestEnv(t *testing.T, serverURL, sessionID, confabSessionID string) {
	t.Helper()
	withHookProvider(t, provider.NameClaudeCode)

	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	cfg := &config.UploadConfig{BackendURL: serverURL, APIKey: "cfb_claude-link-test-key-1234"}
	if err := config.SaveUploadConfig(cfg); err != nil {
		t.Fatalf("SaveUploadConfig: %v", err)
	}
	if err := os.MkdirAll(tempHome+"/.confab/sync/claude-code", 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	saveLinkTestState(t, provider.NameClaudeCode, sessionID, confabSessionID)
}

func saveLinkTestState(t *testing.T, providerName, sessionID, confabSessionID string) {
	t.Helper()
	state := daemon.NewStateForProvider(providerName, sessionID, "/fake/t.jsonl", "/work", 0)
	state.ConfabSessionID = confabSessionID
	if err := state.Save(); err != nil {
		t.Fatalf("save state: %v", err)
	}
}

func claudePostToolUsePayload(t *testing.T, sessionID, command, cwd string, response map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(types.ClaudeHookInput{
		SessionID:     sessionID,
		HookEventName: "PostToolUse",
		ToolName:      config.ToolNameBash,
		CWD:           cwd,
		ToolInput:     map[string]any{"command": command},
		ToolResponse:  response,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return body
}

// assertSingleLink checks the recorder saw exactly one /github-links POST,
// under confabSessionID, carrying wantURL.
func assertSingleLink(t *testing.T, rec *linkRecorder, confabSessionID, wantURL string) {
	t.Helper()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.hits != 1 {
		t.Fatalf("expected exactly 1 /github-links POST, got %d", rec.hits)
	}
	if !strings.Contains(rec.path, "/sessions/"+confabSessionID+"/") {
		t.Errorf("link path = %q, want session %s", rec.path, confabSessionID)
	}
	if got, _ := rec.body["url"].(string); got != wantURL {
		t.Errorf("link url = %q, want %q", got, wantURL)
	}
}

func assertNoLink(t *testing.T, rec *linkRecorder) {
	t.Helper()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.hits != 0 {
		t.Errorf("expected no /github-links POST, got %d", rec.hits)
	}
}

func runPostToolUse(t *testing.T, body []byte) {
	t.Helper()
	var w bytes.Buffer
	if err := handlePostToolUse(bytes.NewReader(body), &w); err != nil {
		t.Fatalf("handlePostToolUse: %v", err)
	}
	if w.Len() != 0 {
		t.Errorf("post-tool-use must write nothing to stdout, got %q", w.String())
	}
}

// A git commit whose message mentions PR creation was given a Confab-Link
// trailer by pre-tool-use (commit wins), so post-tool-use must link the commit.
func TestPostToolUse_ClaudeCommitMentioningPRCreateLinksCommit(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	const sessionID, confabID = "claude-commit-mentions-pr", "confab-claude-commit-mentions-pr"
	configureClaudeLinkTestEnv(t, server.URL, sessionID, confabID)

	repoDir, sha := initGitRepoWithCommit(t)
	command := `git commit -m "docs: how to run ` + prCreateCmd + `"`
	runPostToolUse(t, claudePostToolUsePayload(t, sessionID, command, repoDir,
		map[string]any{"stdout": "[main " + sha[:7] + "] docs"}))

	assertSingleLink(t, rec, confabID, "https://github.com/example/repo/commit/"+sha)
}

// A chained commit-then-PR-create links only the first operation, matching
// what pre-tool-use asked for (the commit trailer), even when the output
// carries a PR URL.
func TestPostToolUse_ClaudeCommitThenPRCreateLinksOnlyCommit(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	const sessionID, confabID = "claude-commit-then-pr", "confab-claude-commit-then-pr"
	configureClaudeLinkTestEnv(t, server.URL, sessionID, confabID)

	repoDir, sha := initGitRepoWithCommit(t)
	command := `git commit -m "fix" && ` + prCreateCmd + ` --title fix`
	runPostToolUse(t, claudePostToolUsePayload(t, sessionID, command, repoDir,
		map[string]any{"stdout": "[main " + sha[:7] + "] fix\nhttps://github.com/example/repo/pull/9\n"}))

	assertSingleLink(t, rec, confabID, "https://github.com/example/repo/commit/"+sha)
}

// Push is not part of the commit-vs-PR race: push-then-PR-create still links
// the PR.
func TestPostToolUse_ClaudePushThenPRCreateLinksPR(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	const sessionID, confabID = "claude-push-then-pr", "confab-claude-push-then-pr"
	configureClaudeLinkTestEnv(t, server.URL, sessionID, confabID)

	repoDir, _ := initGitRepoWithCommit(t)
	const prURL = "https://github.com/example/repo/pull/10"
	command := `git push -u origin feat && ` + prCreateCmd + ` --title feat`
	runPostToolUse(t, claudePostToolUsePayload(t, sessionID, command, repoDir,
		map[string]any{"stdout": prURL + "\n"}))

	assertSingleLink(t, rec, confabID, prURL)
}

func TestPostToolUse_ClaudeFailedCommitLinksNothing(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	const sessionID, confabID = "claude-failed-commit", "confab-claude-failed-commit"
	configureClaudeLinkTestEnv(t, server.URL, sessionID, confabID)

	repoDir, _ := initGitRepoWithCommit(t)
	runPostToolUse(t, claudePostToolUsePayload(t, sessionID, `git commit -m "x"`, repoDir,
		map[string]any{"exit_code": float64(1), "stderr": "nothing to commit"}))

	assertNoLink(t, rec)
}

func TestPostToolUse_CodexCommitMentioningPRCreateLinksCommit(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	configureCodexLinkTestEnv(t, server.URL)
	const sessionID, confabID = "33333333-3333-3333-3333-333333333333", "confab-codex-commit-mentions-pr"
	saveLinkTestState(t, provider.NameCodex, sessionID, confabID)

	repoDir, sha := initGitRepoWithCommit(t)
	body, err := json.Marshal(types.CodexHookInput{
		SessionID:     sessionID,
		HookEventName: "PostToolUse",
		ToolName:      config.ToolNameBash,
		CWD:           repoDir,
		ToolInput:     map[string]any{"command": `git commit -m "docs: how to run ` + prCreateCmd + `"`},
		ToolResponse:  json.RawMessage(`"[main ` + sha[:7] + `] docs\n"`),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	runPostToolUse(t, body)

	assertSingleLink(t, rec, confabID, "https://github.com/example/repo/commit/"+sha)
}

func TestPostToolUse_CursorCommitMentioningPRCreateLinksCommit(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	configureCursorLinkTestEnv(t, server.URL)
	const sessionID, confabID = "124c525a-aaaa-bbbb-cccc-000000000020", "confab-cursor-commit-mentions-pr"
	saveLinkTestState(t, provider.NameCursor, sessionID, confabID)

	repoDir, sha := initGitRepoWithCommit(t)
	command := `git commit -m "docs: how to run ` + prCreateCmd + `"`
	runPostToolUse(t, cursorPostToolUsePayload(t, sessionID, command, repoDir, "[main "+sha[:7]+"] docs", 0))

	assertSingleLink(t, rec, confabID, "https://github.com/example/repo/commit/"+sha)
}

func TestPostToolUse_CursorCommitThenPRCreateLinksOnlyCommit(t *testing.T) {
	rec := newLinkRecorder()
	server := httptest.NewServer(rec)
	defer server.Close()
	configureCursorLinkTestEnv(t, server.URL)
	const sessionID, confabID = "124c525a-aaaa-bbbb-cccc-000000000021", "confab-cursor-commit-then-pr"
	saveLinkTestState(t, provider.NameCursor, sessionID, confabID)

	repoDir, sha := initGitRepoWithCommit(t)
	command := `git commit -m "fix" && ` + prCreateCmd + ` --title fix`
	output := "[main " + sha[:7] + "] fix\nhttps://github.com/example/repo/pull/11\n"
	runPostToolUse(t, cursorPostToolUsePayload(t, sessionID, command, repoDir, output, 0))

	assertSingleLink(t, rec, confabID, "https://github.com/example/repo/commit/"+sha)
}
