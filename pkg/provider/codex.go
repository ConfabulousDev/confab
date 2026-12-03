package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/hookconfig"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/types"
)

const CodexStateDirEnv = "CONFAB_CODEX_DIR"

type Codex struct{}

var _ Provider = Codex{}

// Name returns the canonical Codex provider name.
func (Codex) Name() string { return NameCodex }

// CLIBinaryName returns "codex" — the binary users install via Codex.
func (Codex) CLIBinaryName() string { return "codex" }

// SupportsCommitLinking reports that Codex installs PreToolUse +
// PostToolUse hooks that drive bidirectional GitHub linking. See
// pkg/hookconfig/codex.go for the hook tables it writes.
func (Codex) SupportsCommitLinking() bool { return true }

// ParseSessionHook reads a Codex SessionStart hook payload.
// ReadSessionHookInput requires and validates transcript_path. The payload's
// model is deliberately not mapped: the backend length-validates
// metadata.model for any provider that sends it.
func (p Codex) ParseSessionHook(r io.Reader) (SessionStart, error) {
	in, err := p.ReadSessionHookInput(r)
	if err != nil {
		return SessionStart{}, err
	}
	return SessionStart{ExternalID: in.SessionID, TranscriptPath: in.TranscriptPath, CWD: in.CWD}, nil
}

// ParseSessionEnd always fails: Codex fires Stop at every agent/turn boundary,
// so confab installs no session-end hook for it and its daemons shut down via
// parent-process liveness. r is not read. The error text is user-visible.
func (Codex) ParseSessionEnd(io.Reader) (SessionEnd, error) {
	return SessionEnd{}, fmt.Errorf("%w for codex; daemons shut down via parent-process liveness. Remove any [[hooks.Stop]] entry that invokes this command from ~/.codex/config.toml", ErrSessionEndNotUsed)
}

// ShouldSpawnForInput inspects the rollout file's session_meta to
// decide whether the firing hook represents a user-initiated rollout
// (true) or a subagent (false).
func (p Codex) ShouldSpawnForInput(in SessionStart) bool {
	info, err := p.ReadSessionInfo(in.TranscriptPath)
	if err != nil {
		// Codex SessionStart can fire before the rollout exists (roughly
		// 5-50ms on a fresh session). Missing files spawn optimistically;
		// the sync loop's descendant discovery catches later subagents.
		// Other errors mean the rollout is unreadable, so refuse.
		if os.IsNotExist(err) {
			return true
		}
		logger.Warn("Codex ShouldSpawnForInput: failed to inspect rollout %s: %v", in.TranscriptPath, err)
		return false
	}
	return info.IsUserSession()
}

// InstallSkills installs the Codex skills shipped with confab (/retro).
func (p Codex) InstallSkills() error {
	stateDir, err := p.StateDir()
	if err != nil {
		return err
	}
	return config.InstallBundledSkills(stateDir, config.SkillProviderCodex)
}

// UninstallSkills removes the Codex skills shipped with confab.
func (p Codex) UninstallSkills() error {
	stateDir, err := p.StateDir()
	if err != nil {
		return err
	}
	return config.UninstallBundledSkills(stateDir)
}

// IsSkillInstalled reports whether a shipped Codex skill exists.
func (p Codex) IsSkillInstalled(name string) bool {
	stateDir, err := p.StateDir()
	if err != nil {
		return false
	}
	return config.IsBundledSkillInstalled(stateDir, name)
}

// InitTranscript reads the root rollout's session_meta and attaches the
// resulting CodexRolloutMetadata to the transcript file so the very first
// uploaded chunk carries codex_rollout metadata. On read failure (missing
// or malformed rollout file) logs at warn level and still attaches the
// bare-minimum metadata (ThreadUUID + RolloutPath) so the backend can
// upsert a row; CWD/Model/etc. stay empty. Matches pre-CF-397 behavior.
// Never returns an error — failure modes are recoverable.
func (p Codex) InitTranscript(target TranscriptRegistrar, transcriptPath, externalID string) error {
	info, err := p.ReadSessionInfo(transcriptPath)
	if err != nil {
		logger.Warn("Codex root session_meta read failed: %v", err)
		// Fall through with zero CodexSessionInfo so the partial metadata
		// still goes out. Backend treats missing fields as "unknown".
	}
	target.SetCodexRollout(&CodexRolloutMetadata{
		ThreadUUID:    externalID,
		RolloutPath:   transcriptPath,
		CWD:           info.CWD,
		Model:         info.Model,
		Source:        info.Source,
		ThreadSource:  info.ThreadSource,
		AgentPath:     info.AgentPath,
		AgentRole:     info.AgentRole,
		AgentNickname: info.AgentNickname,
		// ParentThreadUUID stays "" for the root.
	})
	return nil
}

// DiscoverDescendants queries the local Codex SQLite state DB for every
// descendant of rootThreadUUID, verifies each rollout file exists and looks
// like an actual subagent (ValidateRolloutPath + !IsUserSession check on
// session_meta), and registers verified ones via reg.RegisterCodexRollout.
//
// Idempotent across calls (skips already-tracked filenames). Degrades
// gracefully when the state DB is missing or its schema doesn't match —
// ListSubtree returns (nil, nil) and we return nil. Per-descendant
// verification failures log at warn level and skip the row.
func (p Codex) DiscoverDescendants(reg DescendantRegistrar, rootThreadUUID string) error {
	rows, err := p.ListSubtree(rootThreadUUID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		fileName := filepath.Base(row.RolloutPath)
		if reg.IsTracked(fileName) {
			continue
		}
		if err := p.ValidateRolloutPath(row.RolloutPath); err != nil {
			logger.Warn("Codex descendant %s: invalid rollout path %q: %v",
				row.ThreadUUID, row.RolloutPath, err)
			continue
		}
		info, err := p.ReadSessionInfo(row.RolloutPath)
		if err != nil {
			logger.Warn("Codex descendant %s: failed to read session_meta: %v",
				row.ThreadUUID, err)
			continue
		}
		// The DB says this is a descendant, but only trust the row if the
		// rollout itself confirms it's a subagent. Symmetric to provider.IsUserSession.
		if info.IsUserSession() {
			logger.Warn("Codex descendant %s: session_meta says user-session, skipping",
				row.ThreadUUID)
			continue
		}
		// SQLite's `threads.source` mirrors the rollout's polymorphic shape
		// (a 167-char JSON object in recent Codex versions). Use the
		// rollout-side flattened discriminator to stay under the backend's
		// 64-char `source` cap.
		meta := CodexRolloutMetadata{
			ThreadUUID:       row.ThreadUUID,
			ParentThreadUUID: row.ParentThreadUUID,
			RolloutPath:      row.RolloutPath,
			CWD:              row.CWD,
			Model:            row.Model,
			Source:           info.Source,
			ThreadSource:     row.ThreadSource,
			AgentPath:        row.AgentPath,
			AgentRole:        row.AgentRole,
			AgentNickname:    row.AgentNickname,
		}
		reg.RegisterCodexRollout(row.RolloutPath, fileName, false, meta)
		logger.Info("Discovered Codex descendant: thread=%s path=%s",
			row.ThreadUUID, row.RolloutPath)
	}
	return nil
}

// DiscoverWorkflowFiles is a no-op for Codex: workflow subagents are a Claude
// Code harness feature (the Workflow tool) with no Codex equivalent, so there
// are never workflow run dirs to scan. The allow predicate is intentionally
// never invoked, so a Codex session never triggers a backend capability probe.
func (Codex) DiscoverWorkflowFiles(WorkflowRegistrar, func(fileType string) bool) (int, error) {
	return 0, nil
}

// AnnotateChunk attaches Codex-specific chunk metadata. Two concerns are
// handled independently:
//
//   - first_user_message: extracted via ExtractMetadata from the root
//     transcript's chunks (Codex emits the user prompt once at the start).
//     Gated by c.FileType() == "transcript" + !sentFirstUserMessage. The
//     closure `redact` (nil-safe) is applied before attaching.
//
//   - codex_rollout: per-rollout metadata so the backend can upsert the
//     `codex_rollouts` row. Emitted on the FIRST chunk of any Codex rollout
//     (root or descendant) — detected via c.FirstLine() == 1. No
//     persistent state flag is needed; retries preserve FirstLine == 1.
//     Backend upsert is idempotent.
func (p Codex) AnnotateChunk(c ChunkView, sentFirstUserMessage bool, redact func(string) string) AnnotationResult {
	var result AnnotationResult
	if !sentFirstUserMessage && c.FileType() == "transcript" {
		meta := p.ExtractMetadata(c.Lines())
		msg := meta.FirstUserMessage
		if msg != "" {
			if redact != nil {
				msg = redact(msg)
			}
			c.SetFirstUserMessage(msg)
			result.IncludedFirstUserMessage = true
		}
	}
	if roll := c.FileCodexRollout(); roll != nil && c.FirstLine() == 1 {
		c.SetCodexRolloutMetadata(roll)
	}
	return result
}

// WriteHookResponse writes a CodexHookResponse to w.
func (Codex) WriteHookResponse(w io.Writer, suppressOutput bool, systemMessage string) error {
	return json.NewEncoder(w).Encode(types.CodexHookResponse{
		Continue:       true,
		SuppressOutput: suppressOutput,
		SystemMessage:  systemMessage,
	})
}

// IsHooksInstalled delegates to pkg/hookconfig, which parses
// ~/.codex/config.toml and returns true iff a confab command is
// registered under each of SessionStart, PreToolUse and PostToolUse.
func (p Codex) IsHooksInstalled() (bool, error) {
	configPath, err := p.ConfigPath()
	if err != nil {
		return false, err
	}
	return hookconfig.IsCodexHooksInstalled(configPath)
}

var _ HookRefresher = Codex{}

// HooksOutdated delegates to pkg/hookconfig.
func (p Codex) HooksOutdated() (bool, error) {
	configPath, err := p.ConfigPath()
	if err != nil {
		return false, err
	}
	return hookconfig.CodexHooksOutdated(configPath)
}

// RefreshHooks delegates to pkg/hookconfig.
func (p Codex) RefreshHooks() (string, error) {
	configPath, err := p.ConfigPath()
	if err != nil {
		return "", err
	}
	return hookconfig.RefreshCodexHooks(configPath)
}

// FindParentPID walks up the process tree to find the Codex process.
// Mirrors ClaudeCode.FindParentPID for daemon parent-liveness monitoring.
func (p Codex) FindParentPID() int {
	return findParentOrGrandparent(p.IsProcess, "Codex")
}

// IsProcess checks if the given PID is a Codex process.
func (p Codex) IsProcess(pid int) bool {
	cmd := getProcCmdline(pid)
	return p.MatchesProcess(cmd)
}

var codexProcessPattern = regexp.MustCompile(`(?i)\bcodex\b`)

// MatchesProcess checks if a command string matches a Codex invocation.
func (Codex) MatchesProcess(cmd string) bool {
	return codexProcessPattern.MatchString(cmd)
}

func (Codex) StateDir() (string, error) {
	if envDir := os.Getenv(CodexStateDirEnv); envDir != "" {
		return envDir, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}

	return filepath.Join(home, ".codex"), nil
}

func (p Codex) SessionsDir() (string, error) {
	stateDir, err := p.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(stateDir, "sessions"), nil
}

func (p Codex) ConfigPath() (string, error) {
	stateDir, err := p.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(stateDir, "config.toml"), nil
}

func (p Codex) ValidateRolloutPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("must be an absolute path")
	}
	if _, ok := p.SessionIDFromRolloutPath(path); !ok {
		return fmt.Errorf("must be a Codex rollout JSONL file")
	}

	sessionsDir, err := p.SessionsDir()
	if err != nil {
		return err
	}

	cleaned := filepath.Clean(path)
	if pathIsUnderAnyRoot(cleaned, []string{sessionsDir}) {
		return nil
	}
	return fmt.Errorf("must be under Codex sessions directory (%s)", sessionsDir)
}

func (p Codex) ReadHookInput(r io.Reader) (*types.CodexHookInput, error) {
	return types.ReadHookInput(r, "hook input", func(i *types.CodexHookInput) string { return i.SessionID })
}

func (p Codex) ReadSessionHookInput(r io.Reader) (*types.CodexHookInput, error) {
	input, err := p.ReadHookInput(r)
	if err != nil {
		return nil, err
	}
	if input.TranscriptPath == "" {
		return nil, fmt.Errorf("transcript_path is required")
	}
	if err := p.ValidateRolloutPath(input.TranscriptPath); err != nil {
		return nil, fmt.Errorf("invalid transcript_path: %w", err)
	}
	return input, nil
}

// InstallHooks delegates to pkg/hookconfig.
func (p Codex) InstallHooks() (string, error) {
	configPath, err := p.ConfigPath()
	if err != nil {
		return "", err
	}
	return hookconfig.InstallCodexHooks(configPath)
}

// UninstallHooks delegates to pkg/hookconfig.
func (p Codex) UninstallHooks() (string, error) {
	configPath, err := p.ConfigPath()
	if err != nil {
		return "", err
	}
	return hookconfig.UninstallCodexHooks(configPath)
}
