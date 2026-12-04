package git

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestExtractGitInfoFromTranscript_WithGitInfo(t *testing.T) {
	// Create temporary transcript with git info
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	content := `{"type":"session-start","timestamp":"2024-01-01T00:00:00Z"}
{"type":"user","message":"test","cwd":"/tmp/nonexistent","gitBranch":"main","timestamp":"2024-01-01T00:01:00Z"}
{"type":"assistant","message":"response","timestamp":"2024-01-01T00:02:00Z"}`

	if err := os.WriteFile(transcriptPath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if gitInfo == nil {
		t.Fatal("Expected git info, got nil")
	}

	if gitInfo.Branch != "main" {
		t.Errorf("Expected branch 'main', got '%s'", gitInfo.Branch)
	}
}

func TestExtractGitInfoFromTranscript_NoGitInfo(t *testing.T) {
	// Create temporary transcript without git info
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	content := `{"type":"session-start","timestamp":"2024-01-01T00:00:00Z"}
{"type":"user","message":"test","timestamp":"2024-01-01T00:01:00Z"}
{"type":"assistant","message":"response","timestamp":"2024-01-01T00:02:00Z"}`

	if err := os.WriteFile(transcriptPath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if gitInfo != nil {
		t.Errorf("Expected nil git info, got: %+v", gitInfo)
	}
}

func TestExtractGitInfoFromTranscript_EmptyTranscript(t *testing.T) {
	// Create empty transcript
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	if err := os.WriteFile(transcriptPath, []byte(""), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if gitInfo != nil {
		t.Errorf("Expected nil git info for empty transcript, got: %+v", gitInfo)
	}
}

func TestExtractGitInfoFromTranscript_FileNotExists(t *testing.T) {
	gitInfo, err := ExtractGitInfoFromTranscript("/nonexistent/path/transcript.jsonl")
	if err == nil {
		t.Fatal("Expected error for nonexistent file, got nil")
	}

	if gitInfo != nil {
		t.Errorf("Expected nil git info, got: %+v", gitInfo)
	}
}

func TestExtractGitInfoFromTranscript_MalformedJSON(t *testing.T) {
	// Create transcript with malformed JSON lines
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	content := `{"type":"session-start","timestamp":"2024-01-01T00:00:00Z"}
this is not valid json
{"type":"user","message":"test","cwd":"/tmp/test","gitBranch":"develop","timestamp":"2024-01-01T00:01:00Z"}
more invalid json
{"type":"assistant","message":"response","timestamp":"2024-01-01T00:02:00Z"}`

	if err := os.WriteFile(transcriptPath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error (should skip malformed lines), got: %v", err)
	}

	if gitInfo == nil {
		t.Fatal("Expected git info, got nil")
	}

	if gitInfo.Branch != "develop" {
		t.Errorf("Expected branch 'develop', got '%s'", gitInfo.Branch)
	}
}

func TestExtractGitInfoFromTranscript_EmptyGitBranch(t *testing.T) {
	// Create transcript with empty gitBranch field
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	content := `{"type":"session-start","timestamp":"2024-01-01T00:00:00Z"}
{"type":"user","message":"test","cwd":"/tmp/test","gitBranch":"","timestamp":"2024-01-01T00:01:00Z"}
{"type":"assistant","message":"response","timestamp":"2024-01-01T00:02:00Z"}`

	if err := os.WriteFile(transcriptPath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	// Empty gitBranch should be treated as no git info
	if gitInfo != nil {
		t.Errorf("Expected nil git info for empty gitBranch, got: %+v", gitInfo)
	}
}

func TestExtractGitInfoFromTranscript_MultipleBranches(t *testing.T) {
	// Create transcript with multiple gitBranch entries (should use first one)
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	content := `{"type":"session-start","timestamp":"2024-01-01T00:00:00Z"}
{"type":"user","message":"first","cwd":"/tmp/test","gitBranch":"main","timestamp":"2024-01-01T00:01:00Z"}
{"type":"user","message":"second","cwd":"/tmp/test","gitBranch":"feature-branch","timestamp":"2024-01-01T00:02:00Z"}`

	if err := os.WriteFile(transcriptPath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if gitInfo == nil {
		t.Fatal("Expected git info, got nil")
	}

	// Should extract the first occurrence
	if gitInfo.Branch != "main" {
		t.Errorf("Expected branch 'main' (first occurrence), got '%s'", gitInfo.Branch)
	}
}

func TestExtractGitInfoFromTranscript_LargeLine(t *testing.T) {
	// Create transcript with a very large line to test buffer handling
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "test.jsonl")

	// Create a line with a large message field (simulating a large tool response)
	largeMessage := make([]byte, 500*1024) // 500KB
	for i := range largeMessage {
		largeMessage[i] = 'a'
	}

	content := `{"type":"session-start","timestamp":"2024-01-01T00:00:00Z"}
{"type":"assistant","message":"` + string(largeMessage) + `","timestamp":"2024-01-01T00:01:00Z"}
{"type":"user","message":"test","cwd":"/tmp/test","gitBranch":"main","timestamp":"2024-01-01T00:02:00Z"}`

	if err := os.WriteFile(transcriptPath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("Expected no error with large lines, got: %v", err)
	}

	if gitInfo == nil {
		t.Fatal("Expected git info, got nil")
	}

	if gitInfo.Branch != "main" {
		t.Errorf("Expected branch 'main', got '%s'", gitInfo.Branch)
	}
}

// Spec (w1z1): when the transcript's cwd is a live repo, the extracted info
// adds origin's URL, every remote, and the transcript branch's tracking
// remote to the transcript's own branch.
func TestExtractGitInfoFromTranscript_RepoCwdFillsRemoteInfo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available in PATH")
	}
	isolateGitConfig(t)
	repo := initGitRepoWithCommit(t)
	runGit(t, repo, "remote", "add", "origin", "https://github.com/acme/repo.git")
	runGit(t, repo, "remote", "add", "upstream", "https://github.com/upstream-org/repo.git")
	runGit(t, repo, "config", "branch.main.remote", "upstream")

	transcriptPath := filepath.Join(t.TempDir(), "test.jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "cwd": repo, "gitBranch": "main"})
	if err := os.WriteFile(transcriptPath, append(line, '\n'), 0644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	gitInfo, err := ExtractGitInfoFromTranscript(transcriptPath)
	if err != nil {
		t.Fatalf("ExtractGitInfoFromTranscript: %v", err)
	}
	got, _ := json.Marshal(gitInfo)
	want := `{"repo_url":"https://github.com/acme/repo.git","branch":"main","is_dirty":false,"remotes":[` +
		`{"name":"origin","fetch_url":"https://github.com/acme/repo.git","push_url":"https://github.com/acme/repo.git"},` +
		`{"name":"upstream","fetch_url":"https://github.com/upstream-org/repo.git","push_url":"https://github.com/upstream-org/repo.git"}],` +
		`"tracking_remote":"upstream"}`
	if string(got) != want {
		t.Errorf("git info =\n  %s\nwant\n  %s", got, want)
	}
}
