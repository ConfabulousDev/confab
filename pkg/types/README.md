# pkg/types

Shared type definitions used across packages to avoid circular imports.

## Files

| File | Role |
|------|------|
| `types.go` | All shared types, constants, and the JSONL scanner factory |

## Key Types

### `ClaudeHookInput`

Union type for all Claude Code hook events. A single struct carries fields for every hook type — unused fields are zero-valued. This is intentional: the number of hook types is small and their fields are largely orthogonal, so splitting into separate types would add complexity without benefit.

**Always-present fields:** `SessionID` (validated by `ReadClaudeHookInput`). `TranscriptPath` is present for session hooks but not validated at this level — the Claude provider adds that validation.

**Hook-specific fields:**
- `UserPromptSubmit`: `Prompt`
- `PreToolUse` / `PostToolUse`: `ToolName`, `ToolInput`, `ToolUseID`, `ToolResponse`
- `SessionEnd`: `Reason`

### `ClaudeHookResponse` / `PreToolUseResponse`

Response types written to stdout for the harness to consume. `PreToolUseResponse` includes `HookSpecificOutput` (a `PreToolUseOutput`) with permission decisions (allow/deny with instructions). `PreToolUseResponse` is provider-agnostic — Claude Code and Codex both accept the same shape.

### `CodexHookInput` / `CodexHookResponse`

Codex counterparts to the Claude types. `CodexHookInput` is a union type carrying fields from all Codex hook events; `ToolResponseMap()` normalizes Codex's `tool_response` value (the shell tool sends a plain string, other tools send a map) into a `map[string]any`. `CodexHookResponse` is the JSON response sent back to Codex hooks.

### `CursorHookInput`

Union type for Cursor hook events (`sessionStart`, `sessionEnd`), ground-truthed from live `cursor-agent` CLI + Cursor desktop IDE payloads (kata 6kys T1). `ReadCursorHookInput` validates `session_id` via `ValidateSessionID` but, unlike Claude, does **not** require `transcript_path`: it is `null` at sessionStart (the Cursor provider derives it from `WorkspaceRoots[0]` + `SessionID`) and only populated from sessionEnd onward. sessionStart fields: `ConversationID`, `GenerationID`, `Model`, `ComposerMode`, `IsBackgroundAgent`, `CursorVersion`, `WorkspaceRoots`, `UserEmail`; sessionEnd fields: `Reason` (`completed`/`aborted`/`error`/`window_close`/`user_close`), `FinalStatus`, `ErrorMessage`, `DurationMS`. All plain Go types — no variant/`any` field.

### `CursorToolUseHookInput` / `CursorToolUseResponse`

Cursor's `preToolUse`/`postToolUse` hook payload + response (65aq), ground-truthed from real captured payloads. `CursorToolUseHookInput` carries the firing tool's identity (`ToolName`, `ToolInput`, `ToolUseID`) plus `SessionID`/`TranscriptPath`/`CWD`; `tool_output` is kept as raw JSON (`ToolOutputRaw`) and decoded on demand via `ToolOutput()` into `CursorToolOutput{Output, ExitCode}` (absent on preToolUse, present on postToolUse). `ReadCursorToolUseHookInput` validates `session_id` like `ReadCursorHookInput`. `CursorToolUseResponse{Permission, UpdatedInput}` is the preToolUse response: Confabulous Code returns `updated_input` to rewrite the Shell command in place (inject the Confab-Link trailer / PR-body line) rather than Claude's deny+instruct.

### `ValidateSessionID(id)`

Validates that a session ID contains only safe characters (alphanumeric, hyphens, underscores) using the `sessionIDPattern` regex. Called by `ReadHookInput` (shared by every provider's hook reader) to reject malformed session IDs before they reach downstream code.

### `NewJSONLScanner(reader)`

Factory that creates a `bufio.Scanner` with a 10MB buffer (`MaxJSONLLineSize`). Transcript lines can be very large (thinking blocks, tool results), so the default 64KB buffer is insufficient.

## How to Extend

**Adding a field to `ClaudeHookInput`:** Add the field with an explicit snake_case tag (`json:"field_name,omitempty"`). No need to update `ReadClaudeHookInput()` — `json.Unmarshal` handles new fields automatically. If the field requires validation, add the check to `ReadClaudeHookInput()`, which today is a thin wrapper over `ReadHookInput`.

**Adding a new shared type:** Add it here only if it's needed by 2+ packages that would otherwise create a circular import. Package-specific types belong in their own package.

## Invariants

- `ClaudeHookInput.SessionID` is validated as non-empty and safe (alphanumeric, hyphens, underscores only) in `ReadClaudeHookInput()` — all downstream code can assume it's set and safe for use in file paths.
- `ReadHookInput` (shared by every provider's hook reader) uses bounded `io.ReadAll` (limited to `MaxJSONLLineSize`) to prevent memory exhaustion from oversized input.
- `MaxJSONLLineSize` (10MB) must accommodate the largest possible transcript line. Changing this affects every JSONL reader in the codebase.
- Use `NewJSONLScanner` (or at least a `MaxJSONLLineSize` max buffer) for transcript JSONL — never a default-sized `bufio.Scanner`. The sync tracker's larger buffer is the documented exception.

## Dependencies

**Uses:** standard library only

**Used by:** `cmd/`, `pkg/git/`, `pkg/provider/`, `pkg/sync/`
