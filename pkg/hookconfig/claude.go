package hookconfig

import (
	"fmt"
	"iter"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/logger"
)

// claudeProviderFlag is appended to the installed session-start/session-end
// commands (m9mb), like codex/cursor already do. The literal mirrors
// pkg/hookconfig/codex.go's `--provider codex` (a constant would require
// importing pkg/provider, which imports this package — an import cycle).
const claudeProviderFlag = " --provider claude-code"

// claudeMatcher selects one matcher entry of an event: the entry whose
// "matcher" is value or, when set is false, the entry with no "matcher" key
// at all (a null matcher is a key, so it does not count).
type claudeMatcher struct {
	value string
	set   bool
}

func (m claudeMatcher) selects(entry map[string]any) bool {
	v, has := entry["matcher"]
	if !m.set {
		return !has
	}
	return has && v == m.value
}

// claudeHookSpec is one hook Confabulous Code installs in settings.json.
type claudeHookSpec struct {
	event      string
	subcommand string // the `confab hook` subcommand the hook runs
	// providerFlag appends claudeProviderFlag. Only the session hooks carry
	// it; the others keep the command they always had, so existing installs
	// stay as they are.
	providerFlag bool
	// matchers lists the matcher entries the hook goes in, one hook each.
	matchers []claudeMatcher
}

// command is the hook command the binary at binPath writes for s.
func (s claudeHookSpec) command(binPath string) string {
	cmd := binPath + " hook " + s.subcommand
	if s.providerFlag {
		cmd += claudeProviderFlag
	}
	return cmd
}

// installedBy reports whether hook is a confab command running s's
// subcommand, from any binary path, with or without the provider flag.
// Legacy "confab sync start/stop" hooks do not count, so `confab setup`
// upgrades them.
func (s claudeHookSpec) installedBy(hook map[string]any) bool {
	cmd, _ := hook["command"].(string)
	return hook["type"] == "command" && isConfabCommand(cmd) && strings.Contains(cmd, "hook "+s.subcommand)
}

var (
	allSessions = []claudeMatcher{{value: "*", set: true}}
	// toolUseMatchers are the tools intercepted for commit and PR linking.
	toolUseMatchers = []claudeMatcher{
		{value: config.ToolNameBash, set: true},              // git commit, gh pr create
		{value: config.ToolNameMCPGitHubCreatePR, set: true}, // GitHub MCP tool
	}
	// noMatcher is the single matcher-less entry (UserPromptSubmit takes no
	// matcher).
	noMatcher = []claudeMatcher{{}}
)

// claudeHooks is every hook Confabulous Code installs in settings.json, in
// the order they are written, one spec per event.
var claudeHooks = []claudeHookSpec{
	{event: "SessionStart", subcommand: "session-start", providerFlag: true, matchers: allSessions},
	{event: "SessionEnd", subcommand: "session-end", providerFlag: true, matchers: allSessions},
	{event: "PreToolUse", subcommand: "pre-tool-use", matchers: toolUseMatchers},
	{event: "PostToolUse", subcommand: "post-tool-use", matchers: toolUseMatchers},
	{event: "UserPromptSubmit", subcommand: "user-prompt-submit", matchers: noMatcher},
}

// isConfabCommand checks if a command string invokes the confab binary.
// More precise than substring contains to avoid false positives.
func isConfabCommand(command string) bool {
	parts := strings.Fields(command)
	if len(parts) == 0 {
		return false
	}
	return filepath.Base(parts[0]) == "confab"
}

// ownsClaudeHook returns the ownership rule for Claude hooks: a command hook
// whose binary is named confab (isConfabCommand), or whose command is
// exactly one binPath writes, with or without the provider flag (pre-m9mb
// session hooks had none). The second clause lets a binary with another name
// (a dev build) manage its own hooks. Mirrors codexCanonical.owns.
func ownsClaudeHook(binPath string) func(map[string]any) bool {
	written := map[string]bool{}
	for _, s := range claudeHooks {
		base := binPath + " hook " + s.subcommand
		written[base] = true
		written[base+claudeProviderFlag] = true
	}
	return func(hook map[string]any) bool {
		cmd, _ := hook["command"].(string)
		return hook["type"] == "command" && (isConfabCommand(cmd) || written[cmd])
	}
}

// claudeEntries yields event's matcher entries that are JSON objects, with
// their index in eventHooks. Other entries are logged and skipped, which
// leaves them in place for callers that edit the array.
func claudeEntries(eventHooks []any, event string) iter.Seq2[int, map[string]any] {
	return func(yield func(int, map[string]any) bool) {
		for i, raw := range eventHooks {
			entry, ok := raw.(map[string]any)
			if !ok {
				logger.Debug("settings.json: hooks[%q][%d] has unexpected type %T (expected object), skipping", event, i, raw)
				continue
			}
			if !yield(i, entry) {
				return
			}
		}
	}
}

// entryHooks returns the "hooks" array of matcher entry i of event, or nil
// when it is absent or not an array.
func entryHooks(entry map[string]any, event string, i int) []any {
	raw, exists := entry["hooks"]
	if !exists {
		return nil
	}
	hooks, ok := raw.([]any)
	if !ok {
		logger.Debug("settings.json: hooks[%q][%d].hooks has unexpected type %T (expected array)", event, i, raw)
		return nil
	}
	return hooks
}

// claudeHookObjects yields the hooks of matcher entry i of event that are
// JSON objects, with their index in hooks. Others are logged and skipped.
func claudeHookObjects(hooks []any, event string, i int) iter.Seq2[int, map[string]any] {
	return func(yield func(int, map[string]any) bool) {
		for j, raw := range hooks {
			hook, ok := raw.(map[string]any)
			if !ok {
				logger.Debug("settings.json: hooks[%q][%d].hooks[%d] has unexpected type %T (expected object), skipping", event, i, j, raw)
				continue
			}
			if !yield(j, hook) {
				return
			}
		}
	}
}

// installClaudeHooks puts every claudeHooks hook for binPath into settings.
// In the entry for its matcher, a hook replaces the first hook confab owns or
// is appended; with no such entry, a new one is appended. Confab hooks in
// other entries are left alone.
func installClaudeHooks(settings *config.ClaudeSettings, binPath string) error {
	owned := ownsClaudeHook(binPath)
	for _, s := range claudeHooks {
		eventHooks := settings.GetEventHooks(s.event)
		for _, m := range s.matchers {
			hook := map[string]any{"type": "command", "command": s.command(binPath)}
			eventHooks = installHookFor(eventHooks, s.event, m, hook, owned)
		}
		if err := settings.SetEventHooks(s.event, eventHooks); err != nil {
			return err
		}
	}
	return nil
}

// installHookFor puts hook into the entry of eventHooks that m selects and
// returns the updated array.
func installHookFor(eventHooks []any, event string, m claudeMatcher, hook map[string]any, owned func(map[string]any) bool) []any {
	for i, entry := range claudeEntries(eventHooks, event) {
		if !m.selects(entry) {
			continue
		}
		hooks := entryHooks(entry, event, i)
		for j, existing := range claudeHookObjects(hooks, event, i) {
			if owned(existing) {
				hooks[j] = hook
				return eventHooks
			}
		}
		entry["hooks"] = append(hooks, hook)
		return eventHooks
	}
	entry := map[string]any{"hooks": []any{hook}}
	if m.set {
		entry["matcher"] = m.value
	}
	return append(eventHooks, entry)
}

// uninstallClaudeHooks removes every hook confab owns from the events
// claudeHooks covers. Entries it empties are dropped, and so is an event (and
// the "hooks" object) left empty. Everything else, including entries that
// were already empty and anything that is not an object, stays as it was.
func uninstallClaudeHooks(settings *config.ClaudeSettings, binPath string) error {
	owned := ownsClaudeHook(binPath)
	isOwned := func(raw any) bool {
		hook, ok := raw.(map[string]any)
		return ok && owned(hook)
	}
	for _, s := range claudeHooks {
		event := s.event
		eventHooks := settings.GetEventHooks(event)
		emptied := map[int]bool{}
		changed := false
		for i, entry := range claudeEntries(eventHooks, event) {
			hooks := entryHooks(entry, event, i)
			kept := slices.DeleteFunc(slices.Clone(hooks), isOwned)
			if len(kept) == len(hooks) {
				continue
			}
			changed = true
			if len(kept) == 0 {
				emptied[i] = true
			} else {
				entry["hooks"] = kept
			}
		}
		if !changed {
			continue
		}
		var remaining []any
		for i, entry := range eventHooks {
			if !emptied[i] {
				remaining = append(remaining, entry)
			}
		}
		if err := settings.SetEventHooks(event, remaining); err != nil {
			return err
		}
	}
	return nil
}

// claudeHooksInstalled reports whether every (event, matcher) pair in
// claudeHooks carries confab's hook for that event.
func claudeHooksInstalled(settings *config.ClaudeSettings) bool {
	for _, s := range claudeHooks {
		for _, m := range s.matchers {
			if !hookInstalledFor(settings.GetEventHooks(s.event), s, m) {
				return false
			}
		}
	}
	return true
}

// hookInstalledFor reports whether an entry of eventHooks that m selects
// holds s's hook.
func hookInstalledFor(eventHooks []any, s claudeHookSpec, m claudeMatcher) bool {
	for i, entry := range claudeEntries(eventHooks, s.event) {
		if !m.selects(entry) {
			continue
		}
		for _, hook := range claudeHookObjects(entryHooks(entry, s.event, i), s.event, i) {
			if s.installedBy(hook) {
				return true
			}
		}
	}
	return false
}

// InstallClaudeHooks installs every Confabulous Code hook (see claudeHooks)
// into the Claude settings.json at settingsPath in one update, preserving
// everything else in the file. Re-installing replaces confab's hooks in
// place, and writes nothing when they are already current. Returns
// settingsPath.
func InstallClaudeHooks(settingsPath string) (string, error) {
	return updateClaudeHooks(settingsPath, installClaudeHooks)
}

// UninstallClaudeHooks removes, in one update, every hook Confabulous Code
// owns (see ownsClaudeHook) from the Claude settings.json at settingsPath,
// including legacy "confab sync start/stop" ones. User hooks that merely look
// similar (`mytool sync start`) are kept, and a file with nothing to remove
// is not rewritten (or created). Returns settingsPath.
func UninstallClaudeHooks(settingsPath string) (string, error) {
	return updateClaudeHooks(settingsPath, uninstallClaudeHooks)
}

// updateClaudeHooks applies edit, with this binary's path, to the settings at
// settingsPath as one atomic update.
func updateClaudeHooks(settingsPath string, edit func(*config.ClaudeSettings, string) error) (string, error) {
	binPath, err := BinaryPath()
	if err != nil {
		return "", fmt.Errorf("failed to get binary path: %w", err)
	}
	if err := config.AtomicUpdateSettingsAt(settingsPath, func(settings *config.ClaudeSettings) error {
		return edit(settings, binPath)
	}); err != nil {
		return "", err
	}
	return settingsPath, nil
}

// IsClaudeHooksInstalled reports whether every Confabulous Code hook is in
// the Claude settings.json at settingsPath: each event's confab hook in each
// of its matcher entries. A partial install (say, PreToolUse without the
// GitHub MCP entry) reads as not installed, so `confab setup` completes it.
// A missing file reads as not installed.
func IsClaudeHooksInstalled(settingsPath string) (bool, error) {
	settings, err := config.ReadSettingsAt(settingsPath)
	if err != nil {
		return false, fmt.Errorf("failed to read settings: %w", err)
	}
	return claudeHooksInstalled(settings), nil
}
