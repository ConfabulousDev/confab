package provider

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/ConfabulousDev/confab/pkg/config"
)

// ErrNoProvider is returned by Get/NormalizeName when the provider name is
// empty. The empty name used to silently alias to claude-code; that fallback
// was a correctness hazard now that multiple providers exist (kata frm7), so
// callers must pass a concrete provider name (or route through DetectInstalled).
var ErrNoProvider = errors.New("no provider specified")

const (
	NameClaudeCode = "claude-code"
	NameCodex      = "codex"
	NameOpencode   = "opencode"
	NameCursor     = "cursor"
)

// SessionStart is the provider-normalized view of a session-start hook
// payload, returned by Provider.ParseSessionHook and read by the spawn gate
// (Provider.ShouldSpawnForInput).
//
// Its JSON tags are the wire contract with the --bg-daemon child process:
// cmd.daemonLaunchInput embeds this struct and is marshalled verbatim. Never
// rename or retag a field; the launch JSON is pinned by cmd's golden test
// (spawn_wire_test.go) because an old hook binary can spawn a new daemon
// binary after an auto-update, and vice versa.
type SessionStart struct {
	ExternalID string `json:"external_id"`
	// TranscriptPath is non-empty and validated for the file-based providers
	// (Claude, Codex, Cursor): their ParseSessionHook returns a usable path or
	// an error. OpenCode has no transcript file, so it is always "".
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	// ParentPID is a payload-authoritative OS process id of the agent (only
	// OpenCode's plugin sends one). 0 means cmd walks the process tree.
	ParentPID int `json:"parent_pid,omitempty"`
	// SessionParentID is the provider session's parent session id (OpenCode
	// subagents only); Opencode.ShouldSpawnForInput refuses a non-empty one.
	// Distinct from ParentPID, which is an OS process id.
	SessionParentID string `json:"session_parent_id,omitempty"`
	// Model is the session-constant LLM model name, set only by Cursor (its
	// JSONL carries none). The daemon stamps it onto chunk metadata (spm9).
	Model string `json:"model,omitempty"`
}

// ErrSessionEndNotUsed is wrapped by ParseSessionEnd for a provider that
// installs no session-end hook (Codex). The session-end handler returns it
// unchanged and writes nothing to stdout; every other ParseSessionEnd error
// is bad input, which the handler logs before writing its normal response.
var ErrSessionEndNotUsed = errors.New("session-end is not used")

// SessionEnd is the provider-normalized view of a session-end hook payload,
// returned by Provider.ParseSessionEnd.
type SessionEnd struct {
	// ExternalID is the daemon state key (the provider's session id).
	ExternalID string
	// Event is the backend session_end payload. nil means the provider sends
	// no session_end event (OpenCode).
	Event *SessionEndEvent
}

// SessionEndEvent is the session_end payload: both the backend event body
// (stored verbatim) and the daemon inbox line's "hook_input" object.
//
// Its JSON tags and field order are a cross-binary wire contract: an older
// daemon decodes the inbox line as types.ClaudeHookInput (whose first six
// fields these mirror), and a newer daemon reads lines an older hook wrote.
// Never rename, reorder or add omitempty; the bytes are pinned by
// pkg/daemon's inbox compat tests and pkg/sync's payload goldens.
type SessionEndEvent struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	PermissionMode string `json:"permission_mode"`
	HookEventName  string `json:"hook_event_name"`
	Reason         string `json:"reason"`
}

// TranscriptRegistrar is the minimal surface InitTranscript sees on the
// root transcript's TrackedFile. *sync.TrackedFile satisfies it structurally
// via SetCodexRollout. Lives here (not pkg/sync) to avoid an import cycle.
type TranscriptRegistrar interface {
	SetCodexRollout(*CodexRolloutMetadata)
}

// DescendantRegistrar is the surface DiscoverDescendants uses to register
// newly-discovered sidechain files. *sync.FileTracker satisfies it via
// IsTracked + RegisterCodexRollout.
type DescendantRegistrar interface {
	IsTracked(fileName string) bool
	RegisterCodexRollout(path, fileName string, meta CodexRolloutMetadata)
}

// FileType* are the sync file_type values the backend recognizes for a
// tracked file. FileTypeTranscript is a session's primary transcript/rollout;
// FileTypeAgent is any subagent sidechain (Claude agent-*.jsonl, Codex
// descendant rollouts, OpenCode child sessions, workflow subagent transcripts).
//
// FileTypeWorkflowJournal is the sync file_type for a Claude workflow run's
// journal.jsonl (CF-533). The backend (CF-532) accepts and stores it but
// never Claude-parses it; it is excluded from token/transcript analytics.
// Workflow subagent transcripts use the ordinary FileTypeAgent file_type.
const (
	FileTypeTranscript      = "transcript"
	FileTypeAgent           = "agent"
	FileTypeWorkflowJournal = "workflow_journal"
)

// WorkflowRegistrar is the surface DiscoverWorkflowFiles uses to register
// Claude workflow subagent transcripts + run journals as path-encoded
// sidechain files. *sync.FileTracker satisfies it. SubagentsDir exposes the
// session's <session>/subagents directory (workflow runs live beneath
// subagents/workflows/<runId>/); RegisterSidechainFile tracks a file by its
// backend file_name (forward-slash path-encoded) and reports whether it was
// newly added (vs. an in-place path/type correction of an existing entry).
type WorkflowRegistrar interface {
	SubagentsDir() string
	RegisterSidechainFile(path, name, fileType string) bool
}

// RootTranscriptProvider exposes the session's root transcript path. Providers
// whose subagent files do NOT sit at SubagentsDir() (Cursor keeps them beside
// the transcript at filepath.Dir(transcript)/subagents, not under the
// Claude-shaped <session-id>/subagents) derive their subagents directory from
// this path. *sync.FileTracker satisfies it via RootTranscriptPath. The
// registrar passed to DiscoverDescendants is the *FileTracker, so Cursor
// type-asserts to this (plus WorkflowRegistrar) to reach what it needs.
type RootTranscriptProvider interface {
	RootTranscriptPath() string
}

// OpencodeDescendantRegistrar is the surface Opencode.DiscoverDescendants
// uses to register subagent sessions discovered in OpenCode's local SQLite
// (CF-538). The daemon supplies an implementation that wraps *FileTracker,
// performing capability-gated child registration AND idempotent collector
// goroutine spawn in one call.
//
// *FileTracker does NOT satisfy this interface directly (no collector
// goroutine concept); the daemon's opencodeRegistrar wrapper does.
type OpencodeDescendantRegistrar interface {
	DescendantRegistrar

	// RegisterOpencodeChild registers the child file (path-encoded backend
	// file_name = "opencode/<childID>/messages.jsonl", file_type = "agent")
	// AND ensures a collector goroutine is running for it. Idempotent: a
	// repeat call for an already-tracked + already-collecting child is a
	// no-op. Capability-gated internally on opencode_subagents; when
	// the capability is off, both register and spawn no-op silently (the
	// engine logs the capability state once via resolveCaps).
	RegisterOpencodeChild(childSessionID, localPath string)
}

// ChunkView is the structural view of a chunk + its source file that
// AnnotateChunk reads from and writes back into. pkg/sync's chunkView
// adapter satisfies it. Setters mutate the underlying chunk's metadata in
// place; accessors return read-only snapshots.
type ChunkView interface {
	FileType() string
	FirstLine() int
	Lines() []string
	// FilePath is the absolute path of the source file this chunk was read
	// from. Cursor uses it to stat the transcript mtime (latest_message_at)
	// and to derive the session id for the CLI meta.json title lookup.
	FilePath() string
	FileCodexRollout() *CodexRolloutMetadata
	SetCodexRolloutMetadata(*CodexRolloutMetadata)
	SetSummary(string)
	SetFirstUserMessage(string)
	// SetLatestMessageAt records an explicit session timestamp on the chunk
	// metadata (Cursor only — its JSONL lines have no per-line timestamp).
	SetLatestMessageAt(time.Time)
}

// SummaryLink describes a parent-session summary link extracted from a
// Claude transcript chunk. The engine HTTPs them after AnnotateChunk
// returns; the provider remains side-effect-free.
type SummaryLink struct {
	Summary  string
	LeafUUID string
}

// AnnotationResult is the structured return from AnnotateChunk.
// IncludedFirstUserMessage tells the engine whether to flip its
// sentFirstUserMessage flag. SummaryLinks (Claude only) tells the engine
// which parent summaries to link via the backend.
type AnnotationResult struct {
	IncludedFirstUserMessage bool
	SummaryLinks             []SummaryLink
}

// HookRefresher is an optional capability for providers whose installed
// hooks can go stale (an older matcher, status message, trust hash or binary
// path). `confab setup` refreshes outdated hooks through it and
// `confab status` reports them. Only Codex implements it.
type HookRefresher interface {
	// HooksOutdated reports whether a full hook set is installed but
	// differs from what this binary would write.
	HooksOutdated() (bool, error)
	// RefreshHooks rewrites the outdated hooks in place and returns the
	// path of the file it edited.
	RefreshHooks() (string, error)
}

// Provider abstracts per-tool local behavior. Adding a new provider means
// implementing this interface and registering the instance.
type Provider interface {
	Name() string
	// CLIBinaryName is the OS-level binary name to look up via
	// exec.LookPath when detecting whether the provider is installed
	// locally (e.g. "claude" for Claude Code, "codex" for Codex).
	CLIBinaryName() string
	StateDir() (string, error)
	FindParentPID() int
	IsProcess(pid int) bool

	// SupportsCommitLinking reports whether this provider's hook system
	// can drive bidirectional GitHub linking (commit-trailer + PR-body
	// injection via PreToolUse; commit/PR URL linking via PostToolUse).
	// Used by cmd/ handlers to silently no-op for providers that don't
	// install those events.
	SupportsCommitLinking() bool

	// ParseSessionHook reads a SessionStart-style hook payload from r and
	// returns the provider-normalized SessionStart. File-based providers
	// return a validated, non-empty TranscriptPath or an error; OpenCode
	// fills cwd/parent from its SQLite DB when the payload lacks them.
	ParseSessionHook(r io.Reader) (SessionStart, error)

	// ParseSessionEnd reads a session-end hook payload from r. It is strict
	// (file-based providers require and validate transcript_path, with no
	// derivation) and does no I/O beyond r. A provider that installs no
	// session-end hook returns an error wrapping ErrSessionEndNotUsed
	// without reading r.
	ParseSessionEnd(r io.Reader) (SessionEnd, error)

	InstallHooks() (string, error)
	UninstallHooks() (string, error)
	IsHooksInstalled() (bool, error)

	// InstallSkills installs the bundled skills for this provider's local
	// skill layout.
	InstallSkills() error
	UninstallSkills() error
	IsSkillInstalled(name string) bool

	// WalkUpToRoot returns the root session ID and its rollout path. For
	// providers without a separate root file identifier (Claude Code),
	// rootPath is "".
	WalkUpToRoot(sessionID string) (rootID, rootPath string, err error)

	// ShouldSpawnForInput is the per-provider gate on whether a fresh
	// SessionStart should result in a daemon. cmd calls it after any
	// WalkUpToRoot rewrite. Codex returns false for subagent rollouts,
	// OpenCode for sessions with a SessionParentID; Claude and Cursor are
	// always true.
	ShouldSpawnForInput(in SessionStart) bool

	// WriteHookResponse writes a hook response payload to w. The response
	// shape is provider-specific but the (continue, suppressOutput,
	// systemMessage) tuple is shared.
	WriteHookResponse(w io.Writer, suppressOutput bool, systemMessage string) error

	// InitTranscript is called from sync.Engine.Init AFTER the backend has
	// returned the initial sync state and the transcript file has been
	// registered in the tracker. Codex reads session_meta and attaches
	// codex_rollout metadata to the root transcript so the first chunk
	// uploaded carries it. Claude is a no-op. The engine logs+continues on
	// error; implementations may return one for true I/O failures.
	InitTranscript(target TranscriptRegistrar, transcriptPath, externalID string) error

	// DiscoverDescendants is called once per SyncAll cycle, BEFORE the BFS
	// loop. Providers with an external discovery model (Codex: SQLite
	// subtree walk) register newly-discovered sidechain files via reg.
	// Must be idempotent across calls (skip already-tracked filenames).
	// Claude is a no-op (its agents are discovered transitively from
	// transcript content, handled in tracker.DiscoverNewFiles).
	DiscoverDescendants(reg DescendantRegistrar, externalID string) error

	// DiscoverWorkflowFiles is called once per SyncAll cycle, alongside
	// DiscoverDescendants, to register Claude workflow subagent transcripts
	// (subagents/workflows/<runId>/agent-<id>.jsonl) and run journals
	// (.../journal.jsonl) as path-encoded sidechain files (CF-533). The
	// allow predicate is supplied by the engine and gates each file by its
	// file_type against backend capability ("agent" → workflow_files,
	// "workflow_journal" → workflow_journal); the provider calls it only
	// after it has a candidate file, so non-workflow sessions never trigger
	// a backend capability probe. Returns the count of newly-registered
	// files (for logging). Claude scans the filesystem; Codex is a no-op
	// (no Workflow-tool equivalent). Must be idempotent across calls.
	DiscoverWorkflowFiles(reg WorkflowRegistrar, allow func(fileType string) bool) (int, error)

	// AnnotateChunk is called for every chunk read from a tracked file,
	// BEFORE upload. Providers attach provider-specific chunk metadata
	// (codex_rollout, first_user_message, summary). The redact closure is
	// nil-safe; providers must guard `if redact != nil { ... }` before
	// applying. Engine inspects the returned AnnotationResult to flip its
	// sentFirstUserMessage flag and dispatch any extracted summary links.
	AnnotateChunk(c ChunkView, sentFirstUserMessage bool, redact func(string) string) AnnotationResult

	// ScanSessions returns the user-initiated sessions discoverable on
	// disk for this provider, sorted oldest first. Subagent rollouts and
	// other non-user transcripts are filtered out.
	ScanSessions() ([]SessionInfo, error)

	// FindSessionByID resolves a full or partial session ID to its full
	// ID and transcript path. For providers with a thread tree (Codex)
	// this walks up to the root so the returned (id, path) refer to the
	// top-most user session — callers that want the unwalked rollout use
	// provider-specific methods.
	FindSessionByID(partialID string) (id, transcriptPath string, err error)

	// ExtractMetadata parses summary, first user message, and
	// (Claude-only) summary links from in-memory transcript lines.
	// Implementations cap the line count to bound cost.
	ExtractMetadata(lines []string) SessionMetadata

	// DefaultCWD returns the working directory to record alongside an
	// upload for this transcript path. Claude derives from the path;
	// Codex reads session_meta.cwd with a path-dir fallback.
	DefaultCWD(transcriptPath string) string

	// OnAlreadyRunning is invoked by maybeSpawnDaemon when a spawn is
	// denied because a daemon for this externalID is already alive.
	// Most providers no-op (hook deduplication is the normal path).
	// OpenCode logs a warning because, for opencode, this state means a
	// parallel process resumed the same session — an unsupported workflow.
	OnAlreadyRunning(externalID string)
}

// registry lists every supported provider, in the canonical order that
// detection, status, setup, remove, uninstall and help text follow. It is the
// one place a provider is registered (kata 87cd): Get, All, OrderedNames and
// NamesHelp all derive from it.
var registry = []Provider{ClaudeCode{}, Codex{}, Opencode{}, Cursor{}}

// All returns every registered provider in registry order. Returns a fresh
// copy each call.
func All() []Provider {
	return slices.Clone(registry)
}

// OrderedNames returns the canonical provider names in registry order.
// Returns a fresh copy each call.
func OrderedNames() []string {
	names := make([]string, len(registry))
	for i, p := range registry {
		names[i] = p.Name()
	}
	return names
}

// NamesHelp renders the provider names for help and error text, in registry
// order: "claude-code, codex, opencode, or cursor".
func NamesHelp() string {
	names := OrderedNames()
	return strings.Join(names[:len(names)-1], ", ") + ", or " + names[len(names)-1]
}

// Get returns the registered Provider for name. An empty name is an explicit
// error (ErrNoProvider) rather than a silent claude-code fallback (kata frm7).
func Get(name string) (Provider, error) {
	if name == "" {
		return nil, ErrNoProvider
	}
	for _, p := range registry {
		if p.Name() == name {
			return p, nil
		}
	}
	return nil, fmt.Errorf("unsupported provider %q (expected one of: %s)", name, NamesHelp())
}

// BindingFor resolves the backend binding for (provider name, configDir). It is
// the single place that pairs a provider with config-dir binding resolution
// (kata hpec): it looks up the registered provider's DEFAULT config dir so an
// empty (or canonically-default) configDir collapses to the default binding
// (top-level config). It takes a name, not a Provider, so a GetWithDir
// override (whose StateDir() is the custom dir) can never make every dir look
// "default" (kata r50m). An unknown name yields a non-default binding, so a
// session that cannot be placed never syncs to the default backend.
func BindingFor(name, configDir string) config.Binding {
	p, err := Get(name)
	if err != nil {
		return config.Binding{Provider: name, Dir: configDir}
	}
	def, _ := p.StateDir()
	return config.ResolveBinding(p.Name(), configDir, def)
}

// GetWithDir returns a provider configured to install into / resolve against a
// non-default config dir (kata hpec). Only claude-code is wired this ticket;
// codex/opencode return an error until their fast-follow adds the override.
// dir == "" is equivalent to Get(name).
func GetWithDir(name, dir string) (Provider, error) {
	if dir == "" {
		return Get(name)
	}
	canonicalName, err := NormalizeName(name)
	if err != nil {
		return nil, err
	}
	switch canonicalName {
	case NameClaudeCode:
		return ClaudeCode{configDirOverride: dir}, nil
	default:
		return nil, fmt.Errorf("custom --config-dir is not yet supported for provider %q", canonicalName)
	}
}

// NormalizeName returns the canonical provider name. Backed by the
// registry so it can't drift from the Provider list. An empty name returns
// ErrNoProvider via Get (no implicit claude-code fallback; kata frm7).
func NormalizeName(name string) (string, error) {
	p, err := Get(name)
	if err != nil {
		return "", err
	}
	return p.Name(), nil
}
