# Claude Code Hook Input Examples

These JSON files show the format of hook input that Claude Code sends to confab via stdin. (Codex uses a different format; see `CodexHookInput` in `pkg/types/types.go`.)

## When hooks are triggered

These examples cover the session hooks (confab also installs PreToolUse, PostToolUse and UserPromptSubmit):

- **SessionStart**: When a Claude Code session begins
- **SessionEnd**: When a session ends (user exits, timeout, etc.)

## Fields

| Field | Description |
|-------|-------------|
| `session_id` | Unique session identifier (UUID) |
| `transcript_path` | Path to the session's JSONL transcript file |
| `cwd` | Working directory where Claude Code was launched |
| `permission_mode` | Permission mode (e.g., "default") |
| `hook_event_name` | Event type ("SessionStart" or "SessionEnd") |
| `reason` | Why the event occurred (e.g., "exit") |

## Usage

These are reference examples only. In practice, Claude Code invokes confab hooks automatically:

```bash
# Configured in ~/.claude/settings.json by `confab hooks add`
confab hook session-start --provider claude-code   # Called on SessionStart (reads JSON from stdin)
confab hook session-end --provider claude-code     # Called on SessionEnd (reads JSON from stdin)
```

For manual testing of sync commands, first set `transcript_path` to the absolute path of a real transcript under `~/.claude/projects/` (the path is validated), then:

```bash
cat examples/hook-input/test_hook_input.json | ./confab sync start
```

**Warning**: This spawns a real background daemon process. Use with caution.
