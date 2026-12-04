package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// GetBinaryPath returns the absolute path to the confab binary
func GetBinaryPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("failed to get executable path: %w", err)
	}

	// Resolve symlinks
	realPath, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("failed to resolve symlinks: %w", err)
	}

	return realPath, nil
}

// Tool names for PreToolUse/PostToolUse hook matching.
const (
	ToolNameBash              = "Bash"
	ToolNameMCPGitHubCreatePR = "mcp__github__create_pull_request"
	// ToolNameCursorShell is Cursor's shell tool name (its equivalent of
	// Bash); both `git commit` and `gh pr create` run through it.
	ToolNameCursorShell = "Shell"
)
