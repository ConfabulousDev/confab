package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ConfabulousDev/confab/pkg/confabpath"
	"github.com/ConfabulousDev/confab/pkg/logger"
	providerpkg "github.com/ConfabulousDev/confab/pkg/provider"
)

// State represents the daemon's persistent state
type State struct {
	Provider        string    `json:"provider,omitempty"`
	ExternalID      string    `json:"external_id"`
	TranscriptPath  string    `json:"transcript_path"`
	CWD             string    `json:"cwd"`
	PID             int       `json:"pid"`
	ParentPID       int       `json:"parent_pid,omitempty"` // Claude Code process ID
	InboxPath       string    `json:"inbox_path"`           // Path to event inbox (JSONL)
	StartedAt       time.Time `json:"started_at"`
	ConfabSessionID string    `json:"confab_session_id,omitempty"` // Backend session ID (set after Init)
}

// NewStateForProvider creates a daemon state under a provider namespace.
func NewStateForProvider(provider, externalID, transcriptPath, cwd string, parentPID int) *State {
	inboxPath, _ := GetInboxPathForProvider(provider, externalID)

	return &State{
		Provider:       provider,
		ExternalID:     externalID,
		TranscriptPath: transcriptPath,
		CWD:            cwd,
		PID:            os.Getpid(),
		ParentPID:      parentPID,
		InboxPath:      inboxPath,
		StartedAt:      time.Now(),
	}
}

// GetStatePathForProvider returns the state file path,
// ~/.confab/sync/<provider>/<id>.json. An empty provider is
// provider.ErrNoProvider: the pre-v0.16 flat layout is retired.
func GetStatePathForProvider(provider, externalID string) (string, error) {
	if provider == "" {
		return "", providerpkg.ErrNoProvider
	}
	return confabpath.Subpath("sync", provider, externalID+".json")
}

// GetInboxPathForProvider returns the inbox file path,
// ~/.confab/sync/<provider>/<id>.inbox.jsonl. An empty provider is
// provider.ErrNoProvider.
func GetInboxPathForProvider(provider, externalID string) (string, error) {
	if provider == "" {
		return "", providerpkg.ErrNoProvider
	}
	return confabpath.Subpath("sync", provider, externalID+".inbox.jsonl")
}

// LoadStateForProvider reads a provider's state file. It returns (nil, nil)
// when the file does not exist.
func LoadStateForProvider(provider, externalID string) (*State, error) {
	path, err := GetStatePathForProvider(provider, externalID)
	if err != nil {
		return nil, err
	}
	state, err := loadStateAt(path)
	if err != nil || state == nil {
		return nil, err
	}
	if state.Provider == "" {
		state.Provider = provider
	}
	return state, nil
}

func loadStateAt(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read sync state file (%s): %w", path, err)
	}

	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("sync state file has invalid JSON (%s): %w", path, err)
	}

	return &state, nil
}

// Save writes the state to disk
func (s *State) Save() error {
	path, err := GetStatePathForProvider(s.Provider, s.ExternalID)
	if err != nil {
		return err
	}

	// Ensure directory exists
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create sync directory: %w", err)
	}

	// Marshal state to JSON
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal state: %w", err)
	}

	// Write atomically via temp file
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write state file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to rename state file: %w", err)
	}

	return nil
}

// Delete removes the state file from disk
func (s *State) Delete() error {
	path, err := GetStatePathForProvider(s.Provider, s.ExternalID)
	if err != nil {
		return err
	}

	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete state file: %w", err)
	}

	return nil
}

// DeleteWithInbox removes both the state file and the per-state inbox
// file. Best-effort: both deletes are attempted even if one fails. The
// first non-nil error is returned so the caller can log it; both deletes
// are tried regardless. Idempotent — missing files are not errors.
//
// Used by daemon shutdown and the reaper (CF-549 F-up A) so the two-file
// cleanup is consistent and a single failure can't strand the other file.
func (s *State) DeleteWithInbox() error {
	var firstErr error
	if s.InboxPath != "" {
		if err := os.Remove(s.InboxPath); err != nil && !os.IsNotExist(err) {
			firstErr = fmt.Errorf("delete inbox: %w", err)
		}
	}
	if err := s.Delete(); err != nil {
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// IsDaemonRunning checks if the daemon process is still alive
func (s *State) IsDaemonRunning() bool {
	return isProcessRunning(s.PID)
}

// isProcessRunning checks if a process with the given PID is still alive
func isProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}

	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	// Send signal 0 to check if process exists
	err = process.Signal(syscall.Signal(0))
	return err == nil
}

// ListAllStates returns the state files of every provider, read from each
// subdirectory of ~/.confab/sync. Files directly under ~/.confab/sync (the
// pre-v0.16 flat layout) are ignored.
func ListAllStates() ([]*State, error) {
	syncDir, err := confabpath.Subpath("sync")
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(syncDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read sync directory: %w", err)
	}

	var states []*State
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		provider := entry.Name()
		providerStates, err := listStatesInDir(filepath.Join(syncDir, provider), provider)
		if err != nil {
			logger.Debug("Skipping provider state dir %s: %v", provider, err)
			continue
		}
		states = append(states, providerStates...)
	}

	return states, nil
}

func listStatesInDir(dir, provider string) ([]*State, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var states []*State
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		state, err := loadStateAt(path)
		if err != nil {
			logger.Debug("Skipping invalid state file %s: %v", path, err)
			continue
		}
		if state != nil {
			if state.Provider == "" {
				state.Provider = provider
			}
			states = append(states, state)
		}
	}
	return states, nil
}
