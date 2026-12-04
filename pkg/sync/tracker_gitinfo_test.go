package sync

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/provider"
)

// isolateGitConfigForTracker points git's global config at an empty file in
// a temp HOME and disables the system config, so the developer's own git
// config can neither break fixture setup (e.g. commit signing) nor leak into
// the detected git_info. Returns the global config path; a test writes to it
// to simulate a user-level setting.
func isolateGitConfigForTracker(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	global := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(global, nil, 0644); err != nil {
		t.Fatalf("write global gitconfig: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return global
}

const (
	fixtureOriginURL   = "https://github.com/acme/repo.git"
	fixtureUpstreamURL = "https://github.com/upstream-org/repo.git"

	// fixtureRemotesJSON is the `remotes` array for a repo with the
	// fixture origin + upstream remotes, in `git remote -v` order.
	fixtureRemotesJSON = `[{"name":"origin","fetch_url":"https://github.com/acme/repo.git","push_url":"https://github.com/acme/repo.git"},` +
		`{"name":"upstream","fetch_url":"https://github.com/upstream-org/repo.git","push_url":"https://github.com/upstream-org/repo.git"}]`
)

// gitInfoFixture builds the cwd for one git_info table row.
type gitInfoFixture func(t *testing.T, globalConfig string) (cwd string)

func noCwd(*testing.T, string) string { return "" }

func nonexistentCwd(t *testing.T, _ string) string {
	return filepath.Join(t.TempDir(), "deleted-repo")
}

func nonRepoCwd(t *testing.T, _ string) string { return t.TempDir() }

// nonRepoCwdWithGlobalTracking is a plain directory while the user's global
// config sets branch.main.remote, which `git config --get` still reads
// outside a repo (w1z1 D5).
func nonRepoCwdWithGlobalTracking(t *testing.T, globalConfig string) string {
	runGitInTracker(t, t.TempDir(), "config", "--file", globalConfig, "branch.main.remote", "origin")
	return t.TempDir()
}

func repoNoRemotes(t *testing.T, _ string) string { return initGitRepoForTracker(t) }

// repoWithRemotesAndTracking is a repo on main with origin + upstream and
// branch.main.remote = upstream.
func repoWithRemotesAndTracking(t *testing.T, _ string) string {
	dir := initGitRepoForTracker(t)
	runGitInTracker(t, dir, "remote", "add", "origin", fixtureOriginURL)
	runGitInTracker(t, dir, "remote", "add", "upstream", fixtureUpstreamURL)
	runGitInTracker(t, dir, "config", "branch.main.remote", "upstream")
	return dir
}

// repoDetachedHEAD is a repo with remotes whose HEAD is detached.
func repoDetachedHEAD(t *testing.T, globalConfig string) string {
	dir := repoWithRemotesAndTracking(t, globalConfig)
	runGitInTracker(t, dir, "checkout", "--detach")
	return dir
}

// readFirstChunkGitInfo writes line as the only line of a file tracked under
// fileType and returns the first chunk's git_info as JSON ("" when the chunk
// carries no metadata at all).
func readFirstChunkGitInfo(t *testing.T, fileType, line string) string {
	t.Helper()
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	path := transcriptPath
	if fileType == provider.FileTypeAgent {
		path = filepath.Join(tmpDir, "agent-x.jsonl")
		if err := os.WriteFile(transcriptPath, nil, 0644); err != nil {
			t.Fatalf("write transcript: %v", err)
		}
	}
	if err := os.WriteFile(path, []byte(line+"\n"), 0644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	ft := NewFileTracker(transcriptPath)
	ft.InitFromBackendState(map[string]FileState{})
	file := ft.GetTranscriptFile()
	if fileType == provider.FileTypeAgent {
		ft.RegisterSidechainFile(path, filepath.Base(path), provider.FileTypeAgent)
		file = ft.files[filepath.Base(path)]
	}

	chunk, _, err := ft.ReadChunk(file, nil, DefaultMaxChunkBytes)
	if err != nil {
		t.Fatalf("ReadChunk: %v", err)
	}
	if chunk == nil {
		t.Fatal("ReadChunk returned no chunk")
	}
	if chunk.Metadata == nil {
		return ""
	}
	if chunk.Metadata.GitInfo == nil {
		t.Fatalf("chunk metadata without git_info: %+v", chunk.Metadata)
	}
	got, err := json.Marshal(chunk.Metadata.GitInfo)
	if err != nil {
		t.Fatalf("marshal git_info: %v", err)
	}
	return string(got)
}

// Spec (w1z1 D4): a Claude transcript line's git_info is exactly the inline
// gitBranch, plus repo URL, remotes and tracking remote looked up in its cwd.
// With an absent, missing or non-repo cwd it is branch-only (plus a tracking
// remote that git config supplies outside a repo, D5). Agent files carry none.
// These rows pin the git_info wire bytes across the git.RemoteInfo refactor.
func TestFileTracker_ReadChunk_ClaudeGitInfoWireBytes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available in PATH")
	}
	const branchOnly = `{"branch":"main","is_dirty":false}`
	tests := []struct {
		name     string
		fileType string
		cwd      gitInfoFixture
		want     string // "" = no chunk metadata
	}{
		{"cwd absent is branch-only", provider.FileTypeTranscript, noCwd, branchOnly},
		{"nonexistent cwd is branch-only", provider.FileTypeTranscript, nonexistentCwd, branchOnly},
		{"non-repo cwd is branch-only", provider.FileTypeTranscript, nonRepoCwd, branchOnly},
		{"non-repo cwd keeps the global tracking remote", provider.FileTypeTranscript, nonRepoCwdWithGlobalTracking,
			`{"branch":"main","is_dirty":false,"tracking_remote":"origin"}`},
		{"repo without remotes is branch-only", provider.FileTypeTranscript, repoNoRemotes, branchOnly},
		{"repo with remotes and tracking", provider.FileTypeTranscript, repoWithRemotesAndTracking,
			`{"repo_url":"https://github.com/acme/repo.git","branch":"main","is_dirty":false,"remotes":` +
				fixtureRemotesJSON + `,"tracking_remote":"upstream"}`},
		{"agent file carries no git_info", provider.FileTypeAgent, repoWithRemotesAndTracking, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			global := isolateGitConfigForTracker(t)
			msg := map[string]any{"type": "user", "gitBranch": "main"}
			if cwd := tt.cwd(t, global); cwd != "" {
				msg["cwd"] = cwd
			}
			line, _ := json.Marshal(msg)

			if got := readFirstChunkGitInfo(t, tt.fileType, string(line)); got != tt.want {
				t.Errorf("git_info =\n  %s\nwant\n  %s", got, tt.want)
			}
		})
	}
}

// Spec (w1z1 D4): a Codex session_meta line's git_info, on both the root
// transcript and descendant agent files, is the cwd's repo URL, remotes,
// detected branch and tracking remote; it is omitted entirely unless the
// cwd has at least one remote. These rows pin the git_info wire bytes
// across the git.RemoteInfo refactor.
func TestFileTracker_ReadChunk_CodexGitInfoWireBytes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available in PATH")
	}
	tests := []struct {
		name string
		cwd  gitInfoFixture
		want string // "" = no chunk metadata
	}{
		{"no cwd has no git_info", noCwd, ""},
		{"nonexistent cwd has no git_info", nonexistentCwd, ""},
		{"non-repo cwd has no git_info", nonRepoCwd, ""},
		{"non-repo cwd with a global tracking remote has no git_info", nonRepoCwdWithGlobalTracking, ""},
		{"repo without remotes has no git_info", repoNoRemotes, ""},
		{"repo with remotes on main", repoWithRemotesAndTracking,
			`{"repo_url":"https://github.com/acme/repo.git","branch":"main","is_dirty":false,"remotes":` +
				fixtureRemotesJSON + `,"tracking_remote":"upstream"}`},
		{"detached HEAD has branch HEAD and no tracking", repoDetachedHEAD,
			`{"repo_url":"https://github.com/acme/repo.git","branch":"HEAD","is_dirty":false,"remotes":` +
				fixtureRemotesJSON + `}`},
	}
	for _, fileType := range []string{provider.FileTypeTranscript, provider.FileTypeAgent} {
		for _, tt := range tests {
			t.Run(fileType+"/"+tt.name, func(t *testing.T) {
				global := isolateGitConfigForTracker(t)
				payload := map[string]any{}
				if cwd := tt.cwd(t, global); cwd != "" {
					payload["cwd"] = cwd
				}
				line, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": payload})

				if got := readFirstChunkGitInfo(t, fileType, string(line)); got != tt.want {
					t.Errorf("git_info =\n  %s\nwant\n  %s", got, tt.want)
				}
			})
		}
	}
}
