package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/types"
	"github.com/spf13/cobra"
)

const (
	// Git commit trailer format
	commitTrailerPrefix = "Confab-Link: "

	// PR body link format: 📝 [Confab link]({session_url})
	prLinkPrefix = "📝 [Confab link]("
	prLinkSuffix = ")"

	// confabLinkedMarkerPrefix is the base of the certification shell comment.
	// The AI appends "<prefix>-<token>" (a short random hex suffix minted per
	// deny) to certify the link lives in a file the hook can't see. The random
	// suffix keeps an incidental mention of the bare "# confab-linked" string
	// (e.g. a PR body or commit message that documents the marker) from being
	// misread as certification and suppressing link injection.
	confabLinkedMarkerPrefix = "# confab-linked"
)

// confabLinkedMarkerPattern matches the certification marker: the prefix, a
// hyphen, exactly four lowercase hex chars, then a non-hex boundary (or end of
// input). The trailing boundary stops a longer hex-ish run in prose (e.g.
// "# confab-linked-deadbeef") from incidentally matching on its first four
// chars. Matching the shape rather than a specific value keeps verification
// stateless — the deny that mints the token and the follow-up check that reads
// it are separate hook invocations.
var confabLinkedMarkerPattern = regexp.MustCompile(regexp.QuoteMeta(confabLinkedMarkerPrefix) + `-[0-9a-f]{4}(?:[^0-9a-f]|$)`)

// newConfabLinkedMarker mints a fresh certification marker with a short random
// hex suffix for the AI to append as a shell comment.
func newConfabLinkedMarker() string {
	return fmt.Sprintf("%s-%04x", confabLinkedMarkerPrefix, rand.IntN(0x10000))
}

// gitCommitPattern matches git commit commands
// Matches: git commit, git commit -m, git -C /path commit, etc.
// The pattern allows flags (starting with -) and their values before "commit"
// Also matches in chains: git add . && git commit -m "..."
var gitCommitPattern = regexp.MustCompile(`\bgit\b\s+(-\S+(\s+\S+)?\s+)*commit\b`)

// gitPushPattern matches git push commands
// Matches: git push, git push origin main, git -C /path push, etc.
var gitPushPattern = regexp.MustCompile(`\bgit\b\s+(-\S+(\s+\S+)?\s+)*push\b`)

// ghPRCreatePattern matches gh pr create commands
// Matches: gh pr create, gh -R owner/repo pr create, etc.
var ghPRCreatePattern = regexp.MustCompile(`\bgh\b\s+(-\S+(\s+\S+)?\s+)*pr\s+create\b`)

var hookPreToolUseCmd = &cobra.Command{
	Use:   "pre-tool-use",
	Short: "Handle PreToolUse hook events",
	Long: `Handler for PreToolUse hook events.

For git commit commands, ensures the commit message includes a Confabulous
Code session URL trailer (Confab-Link: {backend_url}/sessions/{session_id}).

For PR creation (gh pr create, GitHub MCP tool), ensures the PR body includes a
Confabulous Code session link (📝 [Confab link]({backend_url}/sessions/{session_id})).

When the link lives in a file the hook can't see (e.g. via 'git commit -F',
'gh pr create --body-file', or $(cat …)), the agent can certify its presence
by appending the shell comment marker from the deny message ('# confab-linked-'
plus a short random token) to the Bash command. The random suffix keeps a bare
mention of '# confab-linked' in prose from being misread as certification.

For all other tool calls, exits silently (code 0) to allow normal flow.

For Cursor, the matching command is rewritten in place via updated_input
instead; other calls get {"permission":"allow"}.

This command is typically invoked by the provider runtime (Claude Code,
Codex or Cursor), not directly by users. Provider is selected via --provider.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return handlePreToolUse(os.Stdin, os.Stdout)
	},
}

func init() {
	hookCmd.AddCommand(hookPreToolUseCmd)
}

// handlePreToolUse processes PreToolUse hook events.
// Errors are logged but not printed to stderr - tool hooks run frequently
// and visible errors would be too noisy. See SessionStart hook for visible errors.
func handlePreToolUse(r io.Reader, w io.Writer) error {
	if config.IsLinkFromGitHubDisabled() {
		logger.Info("GitHub linking disabled via %s", config.DisableLinkFromGitHubEnv)
		return nil
	}

	p, err := resolveCommitLinkingProvider()
	if err != nil {
		logger.Warn("PreToolUse skipped: %v", err)
		return nil
	}

	// Cursor uses a distinct response shape (permission/updated_input rewrite)
	// instead of Claude/Codex's deny+instruct, so it takes its own path.
	if p.Name() == provider.NameCursor {
		return handlePreToolUseCursor(p, r, w)
	}

	hookInput, err := readToolUseHookInput(p, r)
	if err != nil {
		logger.Warn("Failed to read hook input: %v", err)
		return nil // Exit silently, don't block the firing provider.
	}

	// MCP GitHub PR matcher is Claude-only. Codex managed hooks use
	// Bash for PR creation, so Codex never invokes this branch.
	if hookInput.ToolName == config.ToolNameMCPGitHubCreatePR {
		return handleMCPPRCreate(p, hookInput, w)
	}

	if hookInput.ToolName != config.ToolNameBash {
		return nil
	}

	command, ok := hookInput.ToolInput["command"].(string)
	if !ok || command == "" {
		return nil
	}

	kind := classifyLinkCommand(command)
	if kind == linkNone {
		return nil
	}

	confabSessionID, sessionURL, err := resolveSessionURL(p, hookInput.SessionID, hookInput.TranscriptPath)
	if err != nil {
		logger.Warn("Confab link skipped: %v", err)
		return nil
	}

	if commandContainsConfabLink(command, sessionURL) {
		logger.Info("Confab link already present in command")
		outputPreToolUseDecision(w, "allow", "Confab link present")
		return nil
	}

	marker := newConfabLinkedMarker()
	if kind == linkCommit {
		logger.Info("Requesting Confab link for git commit -> session %s", confabSessionID)
		outputPreToolUseDecision(w, "deny", formatCommitDenyReason(sessionURL, marker))
		return nil
	}

	logger.Info("Requesting Confab link for PR -> session %s", confabSessionID)
	outputPreToolUseDecision(w, "deny", formatBashPRDenyReason(sessionURL, marker))
	return nil
}

// handleMCPPRCreate handles the Claude GitHub MCP PR creation tool. Codex
// doesn't install this matcher, so this is invoked only for Claude.
func handleMCPPRCreate(p provider.Provider, hookInput *toolUseHookInput, w io.Writer) error {
	confabSessionID, sessionURL, err := resolveSessionURL(p, hookInput.SessionID, hookInput.TranscriptPath)
	if err != nil {
		logger.Warn("Confab link skipped: %v", err)
		return nil
	}

	if body, ok := hookInput.ToolInput["body"].(string); ok {
		if strings.Contains(body, sessionURL) {
			logger.Info("Confab link already present in MCP PR body")
			outputPreToolUseDecision(w, "allow", "Session URL already present")
			return nil
		}
	}

	logger.Info("Requesting Confab link for MCP PR -> session %s", confabSessionID)
	outputPreToolUseDecision(w, "deny", formatPRDenyReason(sessionURL))
	return nil
}

// resolveCommitLinkingProvider resolves the --provider hook flag and gates
// on the provider's SupportsCommitLinking. Providers that don't advertise
// support cause the caller to silently no-op.
func resolveCommitLinkingProvider() (provider.Provider, error) {
	p, err := provider.Get(hookProviderName)
	if err != nil {
		return nil, err
	}
	if !p.SupportsCommitLinking() {
		return nil, fmt.Errorf("provider %q does not support GitHub commit linking", p.Name())
	}
	return p, nil
}

// getConfabSessionID returns the Confabulous Code session ID for a firing tool-use
// hook, walking up to the root session when the firing UUID has no daemon
// state of its own (e.g., a Codex subagent ran the tool but the daemon
// state is keyed off the root rollout). Identity for Claude; SQLite walk
// for Codex.
func getConfabSessionID(p provider.Provider, sessionID string) (string, error) {
	state, err := daemon.LoadStateForProvider(p.Name(), sessionID)
	if err != nil {
		return "", err
	}
	if state != nil {
		return state.ConfabSessionID, nil
	}

	rootID, _, _ := p.WalkUpToRoot(sessionID)
	if rootID == "" || rootID == sessionID {
		return "", nil
	}
	rootState, err := daemon.LoadStateForProvider(p.Name(), rootID)
	if err != nil || rootState == nil {
		return "", err
	}
	return rootState.ConfabSessionID, nil
}

// resolveSessionLink returns the Confabulous Code session ID a firing
// tool-use hook links to (walking up to the root session, see
// getConfabSessionID) and the binding-aware upload config of its backend
// (kata hpec). The error is descriptive; callers log it under their own
// prefix and skip linking.
func resolveSessionLink(p provider.Provider, sessionID, transcriptPath string) (string, *config.UploadConfig, error) {
	confabSessionID, err := getConfabSessionID(p, sessionID)
	if err != nil || confabSessionID == "" {
		return "", nil, fmt.Errorf("no Confab session ID available (err=%v)", err)
	}
	cfg, err := uploadConfigForHook(p, transcriptPath)
	if err != nil {
		return "", nil, err
	}
	return confabSessionID, cfg, nil
}

// resolveSessionURL is resolveSessionLink plus the session URL that
// pre-tool-use asks the agent (or Cursor's rewrite) to add.
func resolveSessionURL(p provider.Provider, sessionID, transcriptPath string) (confabSessionID, sessionURL string, err error) {
	confabSessionID, cfg, err := resolveSessionLink(p, sessionID, transcriptPath)
	if err != nil {
		return "", "", err
	}
	sessionURL, err = formatSessionURL(confabSessionID, cfg.BackendURL)
	if err != nil {
		return "", "", err
	}
	return confabSessionID, sessionURL, nil
}

// linkKind is the operation a shell command asks to link to the session.
type linkKind int

const (
	linkNone linkKind = iota
	linkCommit
	linkPR
)

// classifyLinkCommand reports whether command is a git commit or a PR
// creation. When it contains both, the earlier match wins, so a commit whose
// message mentions PR creation is a commit, and a chained commit-then-PR is a
// commit. Pre- and post-tool-use share it so they agree on what one command
// links. Push is not classified here: only post-tool-use links it.
func classifyLinkCommand(command string) linkKind {
	commitPos := firstMatch(gitCommitPattern, command)
	prCreatePos := firstMatch(ghPRCreatePattern, command)
	switch {
	case commitPos >= 0 && (prCreatePos < 0 || commitPos < prCreatePos):
		return linkCommit
	case prCreatePos >= 0:
		return linkPR
	default:
		return linkNone
	}
}

func firstMatch(re *regexp.Regexp, s string) int {
	loc := re.FindStringIndex(s)
	if loc == nil {
		return -1
	}
	return loc[0]
}

// commandContainsConfabLink reports whether the command already carries the
// Confabulous Code session link, either as the literal session URL or via a
// confabLinkedMarkerPattern certification (used when the link lives in a
// body/commit file the hook can't see). An empty sessionURL never matches on
// its own.
func commandContainsConfabLink(command, sessionURL string) bool {
	return confabLinkedMarkerPattern.MatchString(command) ||
		(sessionURL != "" && strings.Contains(command, sessionURL))
}

// formatSessionURL returns the session URL derived from the configured backend URL.
// Returns error if backend URL is not configured.
func formatSessionURL(sessionID, backendURL string) (string, error) {
	if backendURL == "" {
		return "", fmt.Errorf("backend URL not configured")
	}
	return strings.TrimSuffix(backendURL, "/") + "/sessions/" + sessionID, nil
}

// formatTrailerLine returns the formatted trailer line
func formatTrailerLine(sessionURL string) string {
	return commitTrailerPrefix + sessionURL
}

// formatPRLink returns the formatted PR body link
func formatPRLink(sessionURL string) string {
	return prLinkPrefix + sessionURL + prLinkSuffix
}

// formatPRDenyReason is the MCP-path deny message: the AI is editing a
// structured body field, so no shell-comment marker advice is included.
func formatPRDenyReason(sessionURL string) string {
	return fmt.Sprintf(
		"✓ Confabulous Code is linking this PR to your session. "+
			"Add this line at the bottom of the PR body:\n\n    %s\n\n"+
			"IMPORTANT: Copy this line verbatim. The value is a URL, NOT a ticket ID like CF-123.",
		formatPRLink(sessionURL),
	)
}

// formatBashPRDenyReason is the Bash gh-pr-create deny message: includes the
// shell-comment marker as an alternative for when the body lives in a file.
func formatBashPRDenyReason(sessionURL, marker string) string {
	return fmt.Sprintf(
		"✓ Confabulous Code is linking this PR to your session. "+
			"Add this line at the bottom of the PR body:\n\n    %s\n\n"+
			"Alternatively, if the Confab link is already in the PR body "+
			"(e.g. via --body-file or $(cat …)), certify it by appending "+
			"this exact shell comment to your gh command:\n\n    %s\n\n"+
			"The marker is a shell comment on the command line ONLY — never put it in the PR title or body.\n\n"+
			"IMPORTANT: Copy the link line verbatim. The value is a URL, NOT a ticket ID like CF-123.",
		formatPRLink(sessionURL),
		marker,
	)
}

func formatCommitDenyReason(sessionURL, marker string) string {
	return fmt.Sprintf(
		"✓ Confabulous Code is linking this commit to your session. "+
			"Add this trailer to the end of your commit message (after any other trailers like Co-Authored-By):\n\n    %s\n\n"+
			"Alternatively, if the Confab link is already in the commit message "+
			"(e.g. via `git commit -F <file>`), certify it by appending "+
			"this exact shell comment to your git command:\n\n    %s\n\n"+
			"The marker is a shell comment on the git command line ONLY — never put it in the commit message.\n\n"+
			"IMPORTANT: Copy the trailer verbatim. The value is a URL, NOT a ticket ID like CF-123.",
		formatTrailerLine(sessionURL),
		marker,
	)
}

func outputPreToolUseDecision(w io.Writer, decision, reason string) {
	response := types.PreToolUseResponse{
		HookSpecificOutput: &types.PreToolUseOutput{
			HookEventName:            "PreToolUse",
			PermissionDecision:       decision,
			PermissionDecisionReason: reason,
		},
	}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		logger.Debug("Failed to write %s response: %v", decision, err)
	}
}
