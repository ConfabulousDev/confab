# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Build and Test Commands

```bash
make build          # Build binary to ./confab
make test           # Run all tests
go test ./...       # Alternative: run all tests
go test ./pkg/daemon/...  # Run tests for a specific package
go test -run TestName ./pkg/daemon/...  # Run a single test
```

## Architecture Overview

`confab` is the CLI for Confabulous Code. It captures Claude Code session transcripts, Codex session rollouts, OpenCode sessions, and Cursor session transcripts and uploads them to a backend. It operates in two modes:

### Sync Mode (Primary)
- **Daemon-based incremental sync**: When a Claude Code, Codex, or Cursor session starts, its `SessionStart`/`sessionStart` hook (OpenCode: the plugin's `session.created`) spawns a background daemon (`confab hook session-start` re-executes itself with the hidden `--bg-daemon` flag; `confab sync start` is an alias)
- The daemon (`pkg/daemon/`) monitors the transcript file and uploads chunks periodically (30s intervals with jitter)
- On session end, the `SessionEnd` hook signals the daemon to do a final sync and shut down
- The daemon is resilient to backend unavailability and will retry on each sync interval

### Manual Mode
- `confab save --provider <name> <session-id> [session-id...]`: Upload specific sessions by ID

### Listing
- `confab list [--local] [--provider <name>] [-s <since>] [--wide]`: Lists local sessions joined with the default backend's sessions (`GET /api/v1/sessions/owned`, gated on the `session_list` capability), with PROVIDER, LOCAL ID and CONFAB ID columns. `--local` skips the backend; an unusable backend falls back to local rows with a stderr notice. See `cmd/README.md`.

### Retrieval
- `confab retro <id>`: Fetch a condensed session transcript from the backend API (used by the `/retro` skill). It always writes `response.json` (metadata only) and `transcript.xml` to a new `os.MkdirTemp` dir (or `--output-dir`), prints their paths on stderr, and never writes data to stdout (kata jvwq). The condensed transcript has user/assistant text and thinking in full but tools only by name and status; raw JSONL adds tool inputs and outputs.
- `confab session download [--output-dir <dir>] <id>`: Download raw JSONL transcript files. By default streams main transcript to stdout; with `--output-dir`, downloads all files (transcript + agents) to a directory, keeping each backend file name's relative subpath (e.g. `opencode/<id>/messages.jsonl`, `subagents/workflows/<run>/journal.jsonl`) so same-basename files don't overwrite each other, and lists each written path on stderr. Unsafe names (absolute, escaping, non-clean) are rejected, and writes go through an `os.Root` (kata wvn0).
- `confab session list-files <id>`: List raw transcript files for a session with metadata (name, type, lines, last updated).

## Key Packages

- **cmd/**: Cobra command handlers (each command file registers itself on `rootCmd` in its `init()`)
- **pkg/daemon/**: Background sync daemon with state management and parent process monitoring
- **pkg/sync/**: Sync engine with client, tracker, and file management (handles incremental uploads)
- **pkg/redactor/**: JSON-aware redaction of sensitive data before upload
- **pkg/config/**: Confabulous Code configuration (`~/.confab/config.json`, backend bindings), shared file helpers (`ReadFileIfExists`, `WriteFileAtomic`) and bundled skills (the installed `SKILL.md` stubs plus the payload `confab skills show` prints; stubs go into provider-local skill dirs: `~/.claude/skills/`, `~/.codex/skills/`, `~/.config/opencode/skills/`, `~/.cursor/skills/`)
- **pkg/hookconfig/**: Per-provider hook install/uninstall for the settings-file providers — edits Claude `~/.claude/settings.json` (it owns the settings.json read/atomic-update plumbing, `claude_settings.go`), Codex `~/.codex/config.toml`, and Cursor `~/.cursor/hooks.json`. Claude's, Codex's, and Cursor's `InstallHooks` / `UninstallHooks` (in `pkg/provider`) delegate here. OpenCode does **not** use this package: it has no settings/config hooks, so `Opencode.InstallHooks` writes a TS plugin to `~/.config/opencode/plugins/` directly (see `pkg/provider/opencode.go`).
- **pkg/http/**: HTTP client with zstd compression, auth, and retry logic
- **pkg/provider/**: `Provider` interface + Claude Code / Codex / OpenCode / Cursor implementations. Owns session discovery (`ScanSessions`, `FindSessionByID`, `DefaultCWD`), metadata extraction (concrete `ExtractMetadata` on Claude/Codex/Cursor), Claude agent-ID parsing, hooks, paths, and Codex tree-walking. `claude_discovery.go` walks `~/.claude/projects/`; `codex_discovery.go` scans `~/.codex/sessions/`; `codex_state.go` reads Codex's local SQLite DB to walk subagent rollouts up to their root. OpenCode has no on-disk transcript file: `opencode_db.go` reads its local SQLite DB at `~/.local/share/opencode/opencode.db`, `opencode_collector.go` materializes complete `{info, parts}` messages into a local JSONL file, and `opencode_session.go` does the assembly + completeness gating (see OpenCode provider differences below). Cursor is file-first like Claude: `cursor.go` derives transcripts at `~/.cursor/projects/<workspace>/agent-transcripts/<id>/<id>.jsonl` and `cursor_subagents.go` captures subagent sidechains (see Cursor provider differences below). Cursor is auto-detected (`provider.DetectInstalled`) via `cursor-agent` on PATH or a present `~/.cursor` state dir. All `cmd/` discovery dispatch routes through this interface. The registry is one ordered slice in `provider.go`; `Get`, `All()`, `OrderedNames()` and `NamesHelp()` (every `--provider` flag's help and the unknown-provider error) derive from it, so adding a provider is one slice entry plus the drift-tested lists named in `pkg/provider/README.md` (kata 87cd).
- **pkg/opencodetest/**: Test fixture builder for the OpenCode SQLite schema. `NewDB(t)` writes a fresh `<t.TempDir()>/opencode.db` with real production tables + indices; `AddSession` / `AddMessage` / `AddPart` chain to seed rows; `UpdateMessage` rewrites a row in place (e.g. a streaming assistant message settling). Shape helpers (`UserTextMessage`, `AssistantMessageFinished`, `TextPart`, `ToolPartCompleted`, …) keep tests declarative. No vendored DB file — every test seeds at runtime.
- **pkg/codextest/**: Reusable Codex SQLite + sessions-tree fixture builder used by tests in `pkg/provider`, `pkg/sync`, `pkg/daemon`, and `cmd`.
- **pkg/confabpath/**: Stdlib-only leaf with `Dir()` / `Subpath(...)` helpers for `~/.confab`. Used everywhere local state paths get built so the home-dir lookup and join happen identically.
- **pkg/pathcanon/**: Stdlib-only leaf: `CanonicalDir` (tilde → abs → clean → eval-symlinks), the binding-key match contract, plus `ExpandTilde`.
- **pkg/logger/**: Singleton file logger with rotation and level filtering; falls back to stderr if the log file can't be opened.
- **pkg/git/**: Git repo info for a working dir or transcript (`DetectGitInfo`, `RemoteInfo`, `GetHeadSHA`, `ToGitHubURL`, `ExtractGitInfoFromTranscript`).
- **pkg/types/**: Shared hook payload/response types (`ClaudeHookInput`, `CodexHookInput`, `OpenCodeHookInput`, `CursorHookInput`, …), the generic `ReadHookInput`, and `NewJSONLScanner`.
- **pkg/backendtest/**: Test-only mock-backend helpers: `ReadRequestBody` (zstd-aware) and `SyncBackend`, the mock sync API shared by the `pkg/sync`, `pkg/daemon` and `cmd` tests.

## Backend

The backend API lives in the sibling repo `../confab-web`. When implementing CLI commands that call backend endpoints, verify the actual API contract by reading handler code there — don't rely solely on ticket specs or documentation.

## Data Flow

1. Claude Code writes transcripts to `~/.claude/projects/<path>/<session-id>.jsonl`; Codex writes rollouts to `~/.codex/sessions/<yyyy>/<mm>/<dd>/rollout-*.jsonl` (see Codex provider differences below)
2. Daemon watches transcript file, reads new lines, applies redaction, uploads as chunks
3. Backend tracks `last_synced_line` per file; daemon syncs only new content
4. Agent sidechain files (`agent-*.jsonl`) are synced alongside the main transcript

### Per-(provider, config dir) backend bindings (kata hpec)

One machine can point different provider config dirs at different backends. `confab setup --provider claude-code --config-dir C1 --backend-url B1` installs hooks/skills into `C1` and stores `{backend_url, api_key}` under `bindings[claude-code][canonicalDir(C1)]` in `~/.confab/config.json`; the default dir keeps using the top-level fields (byte-identical to before this feature). Only credentials are per-binding — `redaction`/`log_level`/`auto_update` stay global.

- **Storage + match contract.** Bindings are keyed by `pkg/pathcanon.CanonicalDir` (tilde→abs→clean→eval-symlinks). `pkg/config/binding.go` owns `ResolveBinding`/`GetUploadConfigFor`/`SetBindingCredentials`/`EnsureAuthenticatedFor`/`BoundDirs`; `provider.BindingFor(name, configDir)` is the single chokepoint that fills the provider's default dir (it takes a provider *name*, so a `GetWithDir` override can't make every dir look default; an unknown name is non-default). In `cmd/`, `resolveProviderTarget` is the one validator for the `--provider`/`--config-dir` flag pair (save, setup, `skills show`, retrieval; kata r50m). `config.EnsureAuthenticatedFor` is the only auth gate: "Run 'confab login' first" for the default binding, the setup message for a custom dir. `config.GetUploadConfig()` is now documented **default/global only** — session-scoped reads must go through the binding.
- **Runtime is derivation-based, not embedded.** Installed hook command strings are unchanged. A Claude hook derives its config dir from `transcript_path` (`<dir>/projects/<enc>/<id>.jsonl` → `ClaudeCode.ConfigDirFromTranscript`), canonicalizes it, and looks up the binding. Because setup and runtime canonicalize the *same* dir, the lookup matches by construction. Claude's `transcript_path` guard (`ClaudeCode.ValidateTranscriptPath`, run by SessionStart/UserPromptSubmit/SessionEnd; UserPromptSubmit shares SessionStart's `buildStandardLaunchArgs`, kata zeqq) accepts `<C>/projects/<enc>/<id>.jsonl` for every bound dir C (`config.BoundDirs`), matched on that same derived key, in addition to the default dir and `CONFAB_CLAUDE_DIR` (kata 1bam); an unbound custom dir is still rejected. A **no-bindings short-circuit** (`configDirForHook` returns the default when `config.BoundDirs` is empty) means pure single-dir users skip derivation entirely and run an unchanged path.
- **Leak-free.** A derived custom dir with no stored binding yields `ErrNoBinding`: the daemon stays unauthenticated (retries; **never** falls back to the default backend) and commit/PR links are skipped — a custom-dir session never silently syncs to the wrong backend.
- **Install retarget.** `provider.GetWithDir(name, dir)` returns a provider whose `StateDir()` is the override; `InstallHooks` passes `p.SettingsPath()` to the `pkg/hookconfig` functions (which take an explicit `settingsPath` and read/update that file directly), so installation honors the custom dir with no env mutation.
- **Scope.** claude-code only this ticket. Codex (derive from rollout `sessions/` path) and OpenCode (config dir ≠ data dir, so the templated plugin must pass it explicitly) are fast-follows; the config/daemon/binding core is already provider-agnostic. `GetWithDir` errors for codex/opencode/cursor until then. `confab save` (kata z0rt) and the retrieval commands (`session *`, `retro`; kata szwk) accept `--provider` + `--config-dir` to target a binding; the `/retro` skill stub installed into a Claude config dir bakes that dir in as `--config-dir '<dir>'`, and `confab skills show --config-dir` passes it into the payload's `confab retro` and `confab session download` commands, so `/retro` fetches from the install dir's backend (kata jpdh); `confab list` (which joins in only the default backend) and the offline commands remain default-dir only.

### Claude workflow subagent files (CF-533)

Claude's `Workflow` tool spawns subagents whose transcripts live nested at `<session>/subagents/workflows/<runId>/agent-<id>.jsonl`, plus a per-run `journal.jsonl`. These carry no `agentId` in the main transcript, so they are **not** found by `ExtractAgentIDsFromMessage`. Instead `provider.ClaudeCode.DiscoverWorkflowFiles` (in `pkg/provider/claude_workflows.go`) scans the `subagents/workflows/` directory each `SyncAll` cycle and registers them via `pkg/sync.FileTracker.RegisterSidechainFile` under **path-encoded** backend `file_name`s, written verbatim (the backend resolves `<runId>` from the path and `<id>` via `path.Base`):

- `subagents/workflows/<runId>/agent-<id>.jsonl` → `file_type=agent`
- `subagents/workflows/<runId>/journal.jsonl` → `file_type=workflow_journal`

`agent-<id>.meta.json`, `wf_<runId>.json`, and the script file are not uploaded. From there they reuse the ordinary incremental/redacted chunk path. This is Claude-only — `Codex.DiscoverWorkflowFiles` is a no-op.

**Capability gating.** Because the CLI may outrun a self-hosted backend, workflow uploads are gated on the backend advertising support via the public `GET /api/v1/capabilities` endpoint (body **is** a flat object of boolean flags — `workflow_files`, `workflow_journal`, `opencode_subagents`, `session_list` — no wrapper; absent keys read as false; the workflow flags shipped by CF-532). The engine (`pkg/sync/engine.go`) probes lazily — only when a workflow run dir actually exists, so non-workflow sessions never probe — caches only definitive answers (a `404` from an old backend → unsupported; a clean `200` → the parsed flags) and re-probes on transient failures. Gating is **per-flag**: `agent` files require `workflow_files`, the journal requires `workflow_journal`. The `journal.jsonl` line schema is documented in `pkg/sync/README.md` as the read contract for the downstream frontend tickets (CF-534/535).

### Codex provider differences

- Codex rollouts live at `~/.codex/sessions/<yyyy>/<mm>/<dd>/rollout-...<uuid>.jsonl`. A "session" is a user-initiated thread; subagents spawn their own rollouts and are tracked in Codex's local SQLite (`~/.codex/state_*.sqlite`, `threads` + `thread_spawn_edges`).
- Codex fires `SessionStart` for every spawned subagent. The shared `buildStandardLaunchArgs` in `cmd/hook_sessionstart.go` calls `p.WalkUpToRoot` (Codex: SQLite walk) to resolve the firing UUID to its top-most root before spawning a daemon — so only one daemon runs per root tree, and subagent SessionStart events for already-tracked trees are no-ops.
- The sync engine calls `Provider.DiscoverDescendants(reg, externalID)` (reg = the tracker, or the daemon-supplied registrar for OpenCode) once per `SyncAll` cycle. Codex's implementation queries the local SQLite state DB (recursive walk under the root UUID); Claude's is a no-op. New subagent rollouts become `file_type=agent` sidechain files under the root's backend session — the same primitive Claude uses for its subagent files.
- The first chunk of every Codex rollout (root or descendant) carries `chunk.metadata.codex_rollout` with the rollout's identity (thread UUID, parent UUID, rollout path, cwd, model, agent metadata). The backend upserts this into `codex_rollouts` keyed by thread UUID. Retries are safe: the metadata rides along again because `FirstLine == 1` is preserved across retries.
- Daemon shutdown for Codex uses parent-process liveness, **not** a `Stop` hook. Codex fires `Stop` at every agent/turn boundary, so a Stop-driven shutdown would prematurely kill the root daemon. `cmd/spawn.go` resolves the Codex parent PID via `Codex.FindParentPID()` and stores it on the daemon; the daemon's main loop exits when that PID dies (same mechanism as Claude Code). `Codex.InstallHooks` installs `[[hooks.SessionStart]]` + `[[hooks.PreToolUse]]` + `[[hooks.PostToolUse]]` (no `Stop`, no `UserPromptSubmit`); `confab hook session-end --provider codex` returns an explicit error.
- GitHub commit/PR linking is wired for Codex (CF-492). The same handlers as Claude (`cmd/hook_pretooluse.go`, `cmd/hook_posttooluse.go`) route by `--provider`. For each Bash invocation, `getConfabSessionID` first tries the firing UUID's daemon state; if missing, it calls `p.WalkUpToRoot` and retries with the root UUID — so subagent-initiated `git commit` / `gh pr create` always link to the user-facing root session.
- Redaction is provider-agnostic. `redactor.RedactJSONLine` walks any JSON line shape, and `FileTracker.ReadChunk` applies it to every tracked file regardless of provider — Codex rollouts get the same pattern set as Claude transcripts, which is what the backend's Codex Redactions analytics card relies on. `CodexRolloutMetadata` fields (cwd, model, agent_*) ride on the first chunk unredacted; see the struct doc in `pkg/provider/codex_rollout.go` before adding free-text fields there.

### OpenCode provider differences

OpenCode has **no on-disk transcript file** — session data lives in a local SQLite database at `~/.local/share/opencode/opencode.db` (or `$XDG_DATA_HOME/opencode/opencode.db`, overridable via `CONFAB_OPENCODE_DB`). Rather than fork the file-based sync core, the daemon **materializes** OpenCode data into a local JSONL file and feeds it through the ordinary pipeline. The HTTP/SSE path that earlier versions used (CF-537) is gone: OpenCode v1.1.10+ ships the local HTTP server off by default, so it couldn't be relied on.

- The TS plugin (`pkg/provider/plugins/confab-sync.ts`) bridges lifecycle (the daemon does the data sync): on `session.created` it fires `confab hook session-start --provider opencode` with `{session_id, cwd, parent_pid}` (plus `parent_id` for subagents). On any allowlisted reconcile event (`session.status`/`session.updated`/`session.compacted`/`session.error` — CF-549) it sends the same payload with `cwd:""`; `Opencode.ParseSessionHook` then resolves `directory` + `parent_id` from SQLite via `OpenCodeDBReader.ReadSessionInfo` (2s context bound, falls back to defaults on error). This is how resumed sessions get a daemon — `session.created` never fires on resume. The plugin's in-process `running` set + a `MAX_DAEMONS=32` cap absorb the reconcile noise so only the first event per session per opencode process pays the shell-out cost. On `dispose` it fires `confab hook session-end --provider opencode` for each session it started. The single session-end handler (`cmd/hook_sessionend.go`) parses it with `Opencode.ParseSessionEnd` (session_id only, no DB lookup, no backend session_end event) and calls `daemon.StopDaemonForProvider(NameOpencode, …)`.
- For OpenCode sessions (`d.providerName == NameOpencode`), the daemon (`pkg/daemon/daemon.go`) sets `transcriptPath` to a **real local materialized file** `~/.confab/opencode/<session-id>/messages.jsonl` and starts an `OpenCodeCollector` goroutine. Because `TrackedFile` separates local `Path` from backend `Name`, the materialized file flows through the existing incremental/redacted/chunked upload unchanged — **no `pkg/sync` changes**. The backend receives the absolute path as `transcript_path` (treated like any Claude/Codex path) and `file_name=messages.jsonl`; provider is `"opencode"`, while the *LLM* provider/model live inside each line's `info.providerID`/`info.modelID`.
- The collector (`opencode_collector.go`) polls the local SQLite DB via `provider.OpenCodeDBReader` every `CONFAB_SYNC_INTERVAL_MS` (default 30s; one knob for both backend sync + collector poll). Each tick opens the DB read-only, runs a single indexed `LEFT JOIN` (verified plan uses `message_session_time_created_id_idx` and `part_message_id_id_idx`), and returns `[]ocRawEnvelope` with `id`/`sessionID`/`messageID` reconstructed from row columns (those keys are *never* stored in `message.data` / `part.data` JSON; the backend types require them). HWM (`m.id > ?`) makes the query incremental — long sessions don't re-fetch the whole history every cycle. Each **complete** message is appended once, in ULID order, stopping at the first incomplete one so the file stays append-only and monotonic. Completeness gating (`opencode_session.go`) is unchanged: user messages are complete on arrival; assistant messages once `info.finish` is non-null or `info.error` is present; only terminal (`completed`/`error`) tool parts are included. Idempotent across restart by re-seeding emitted ids from the existing file. Reconcile-error logging uses a Warn-on-first-then-every-Nth cadence (`N = ceil(60s / interval)`) so a stuck collector is loud without spamming.
- `backendSyncEnabled()` gates the backend `Init` on the materialized file existing, so an OpenCode session never creates an **empty** backend session before its first complete message. Shutdown cancels the collector and waits for it before the final sync.
- Daemon shutdown is **signalled by the plugin's `dispose` → `session-end`** (above), with **parent-PID liveness as a backstop**: the daemon monitors the parent OpenCode process in a dedicated goroutine (`monitorParent`, CF-549 R6 — independent of the sync timer so a hung `SyncAll` cannot delay shutdown) and exits if it dies without a clean `dispose` (e.g. a crash). The parent PID is plugin-authoritative — the plugin sends `parent_pid: process.pid` and the Go side trusts it, but `cmd/spawn.go` still calls `FindParentPID` (which walks the process tree) and logs a Warn when the walked PID differs, as production observability for regex drift (CF-549 M1). The collector retries on the DB indefinitely (file missing, locked, etc. all flow through the Warn cadence), so a long-lived daemon outlives transient DB-availability blips.
- **Multi-process resume** (same opencode session opened in two parallel opencode processes) is detected by the shared state file: the second process's `confab hook session-start` finds the existing daemon alive, calls the new `Provider.OnAlreadyRunning` method, and `Opencode.OnAlreadyRunning` logs a Warn to confab's log file (not opencode stderr). Sync is not fully reliable in this configuration; the limitation is documented and not fixed in CF-549.
- **Stale state-file reaper.** Every `sessionStartFromReader` invocation kicks off a `daemon.ReapStaleStates` goroutine (CF-549 F-up A). It walks every `~/.confab/sync/<provider>/` and removes state + inbox files whose PID is no longer alive, with a 5-second grace window (`reapMinAge`) protecting freshly-spawned daemons from being deleted by their own spawn race. Provider-agnostic — one pass covers Claude / Codex / OpenCode. Both files are deleted together via `(*State).DeleteWithInbox`, so a partial cleanup can't strand the inbox.
- **Subagent suppression:** OpenCode fires `session.created` for subagents too. The plugin forwards the session's `parentID`, and `Opencode.ShouldSpawnForInput` returns false for any session with a parent — so only the user-initiated **root** session spawns a daemon.
- **Subagent sidechain capture (CF-538).** The root daemon discovers every descendant session in the local SQLite DB via `OpenCodeDBReader.ListDescendants` (a recursive CTE over `session.parent_id`, capped at 1000 rows as a cycle defense) and runs a **per-child OpenCodeCollector goroutine** alongside the root's. Each child materializes to a nested local path `~/.confab/opencode/<root>/children/<child>/messages.jsonl` and uploads with backend `file_name = opencode/<child>/messages.jsonl` and `file_type = agent` — same primitive Claude/Codex use. Discovery flows through `Opencode.DiscoverDescendants`, which type-asserts the engine's `DescendantRegistrar` to the daemon-supplied `OpencodeDescendantRegistrar` wrapper (a Warn fires if the assertion misses, surfacing a forgotten setter). The wrapper's `RegisterOpencodeChild` checks the `opencode_subagents` capability flag (cached via the CF-533 `resolveCaps` machinery, paired backend ticket CF-539), materializes a new child once synchronously and then spawns its collector idempotently, then registers via `FileTracker.RegisterSidechainFile` only once the child's materialized file exists (kata azde — the file appears with the first complete message; a missing tracked file would fail every cycle's read). The synchronous first reconcile means a new child uploads in the same `SyncAll` that discovered it (kata tfq0). The offline registrar follows the same rule. Shutdown cancels the root collector (its own context) and every child collector (the shared `childCollectorBase` context), then waits for all `done` channels under a single 2s ceiling. A child the final sync discovers for the first time gets no goroutine: it is materialized once, synchronously, under one deadline shared by all such late children (half the final-sync budget), so the final sync uploads it and nothing writes after the final read (kata tfq0). A vanished child (deleted in OpenCode mid-session) keeps its collector running — the existing 1-Warn-per-minute cadence surfaces the stuck state. Daemon shutdown is `dispose`-signalled with a parent-PID backstop (see above); reset on auth failure rebuilds the registrar with the fresh engine and tracker pointers.
- `AnnotateChunk` sets `first_user_message` on the first transcript chunk (CF-540) — the first user message's first text part, trimmed and redacted — so synced sessions appear in the web session list (the backend hides sessions with neither summary nor first_user_message). No summary is set (OpenCode has none) and no `opencode_rollouts` table exists; the backend reads tokens/cost/model from each line. `ScanSessions`/`FindSessionByID` are supported **offline** (kata t6d5): `ScanSessions` enumerates root sessions straight from the SQLite DB (`OpenCodeDBReader.ListRootSessions`, with the list TITLE coming from a bounded per-session `FirstUserMessageText` read — OpenCode has no summary); `FindSessionByID` prefix-matches and resolves any (partial / descendant) id up to its root, then materializes the root transcript on demand to `~/.confab/opencode/<root>/messages.jsonl` (`MaterializeOpenCodeSession`, a one-shot reuse of the collector's `reconcile`). `confab save --provider opencode` then uploads the root and — via the offline registrar in `cmd/save_opencode.go` (the offline twin of the daemon's `opencodeRegistrar`, driving the same `DiscoverDescendants` seam but materializing children synchronously instead of spawning collectors) — every descendant as an `agent` sidechain, gated on the same `opencode_subagents` capability the daemon honors. Redaction applies automatically via `FileTracker.ReadChunk`, same as other providers.
- **Paths and skills.** OpenCode's config dir is `~/.config/opencode` (override `CONFAB_OPENCODE_CONFIG_DIR`); `Opencode.InstallHooks` writes the plugin under `<config>/plugins/`, and `provider.InstallSkills` installs the bundled `/retro` skill for OpenCode under `<config>/skills/` (its payload has no local raw glob for OpenCode, so it goes straight to `confab session download`). GitHub commit/PR linking is **not** wired (`SupportsCommitLinking()` returns false), so OpenCode installs no PreToolUse/PostToolUse equivalent.

### Disable / uninstall (kata 2n1f)

`confab disable` sets a global `sync_disabled` flag in `~/.confab/config.json` **first**, then `daemon.StopAllDaemons` SIGTERMs every daemon (SIGKILL after `shutdownTimeout`+5s). `confab enable` clears it; `confab setup` clears it too. `confab uninstall` = confirm + disable + `UninstallHooks`/`provider.UninstallSkills` for every provider's default dir and every bound Claude `--config-dir`; it keeps `~/.confab` and the binary, and only lists `.confab-backup-*` files. While the flag is set every `confab hook …` is a silent no-op (gate in `cmd/hook.go`) and daemons exit without uploading. The daemon checks the flag only after saving its state file, which makes disable race-free. Manual commands (`save`, `session …`, `retro`) are not gated. Uninstall with nothing confab-owned present writes nothing (Claude: `hookconfig`'s atomic settings update skips unchanged settings; Cursor: no backup when nothing is removed).

## Hook System

Confabulous Code installs these hooks in `~/.claude/settings.json`, from one spec table (`claudeHooks` in `pkg/hookconfig/claude.go`) and in one settings update per install/uninstall (`hookconfig.InstallClaudeHooks` / `UninstallClaudeHooks` / `IsClaudeHooksInstalled`):
- `SessionStart` + `SessionEnd`: spawn / signal-shutdown the sync daemon
- `PreToolUse` (matchers: `Bash`, `mcp__github__create_pull_request`): injects Confab links into git commits and PR creation
- `PostToolUse` (same matchers): links resulting GitHub artifacts back to the Confabulous Code session
- `UserPromptSubmit`: re-spawns the daemon if it died between turns

The installed Claude `session-start`/`session-end` command strings now carry an explicit `--provider claude-code` (kata m9mb), matching codex/cursor. Install replaces the hook Confabulous Code owns (basename `confab`, or exactly a command this binary writes) in place in each matcher entry, and uninstall removes only owned hooks, so both handle the new shape and old no-flag installs, and a user hook such as `mytool sync start` survives (kata 2jw9). "Installed" means every event's hook in every matcher entry it belongs in: a partial install and legacy `confab sync start/stop` hooks read as not installed, so `confab setup` completes or upgrades them. The machine-invoked `confab hook` command keeps a `claude-code` default (`cmd/hook.go`) as a back-compat safety net for installs predating the migration; the user-facing `confab save` command instead **requires** an explicit `--provider` (no claude-code default); `confab list` takes it optionally and covers every detected provider without it (kata dnat).

The daemon also monitors its parent PID and shuts down if Claude Code exits unexpectedly.

Every `confab hook …` subcommand (all providers) is a silent no-op — drain stdin, exit 0, no stdout — while `sync_disabled` is set (`gateOnSyncDisabled` in `cmd/hook.go`). A new hook subcommand must be added to that gate list.

For Codex, three hook events are installed in `~/.codex/config.toml` (see `pkg/hookconfig/codex.go`):
- `SessionStart`: spawns the sync daemon, with subagent → root walk-up
- `PreToolUse` (matcher: `Bash`): injects the `Confab-Link:` commit trailer and `📝 [Confab link]` PR body line
- `PostToolUse` (matcher: `Bash`): links the resulting commit / PR URL back to the root Confabulous Code session

Daemon shutdown stays parent-PID driven (see Codex provider differences above for why `Stop` / `SessionEnd` and `UserPromptSubmit` are not installed).

Codex's `config.toml` is edited **by ownership, not by position** (kata cd4q). Codex's own config writer (`toml_edit`) puts brand-new top-level tables after the last table and before a trailing comment, so nothing "between two marker comments" is safe to delete; an earlier marker-delimited block lost users' Codex settings that way. `pkg/hookconfig` now:
- locates the byte spans of the tables Confabulous Code owns (via go-toml's `unstable.Parser`): hook handlers whose command is a confab command, groups holding only such handlers, and the `[hooks.state."<configPath>:<event>:<group>:<handler>"]` tables that address them. Every other byte stays as it was.
- replaces its hook group **in place** (appending only on a first install), because Codex's trust keys are positional and moving confab's group would shift the user's own.
- verifies before writing: the config is parsed before and after, everything confab owns is removed from both, and the rest must be identical; otherwise nothing is written.
- writes nothing (and no backup) when the result equals the file.

`confab setup` refreshes an installed-but-outdated Codex hook set through the optional `provider.HookRefresher`, and `confab status` reports it as outdated. When testing by hand, never point the binary at the live `~/.codex/config.toml`: copy it and set `CONFAB_CODEX_DIR`.

For Cursor, four hook events are installed in `~/.cursor/hooks.json` (see `pkg/hookconfig/cursor.go`):
- `sessionStart`: spawns the sync daemon
- `sessionEnd`: signals daemon shutdown (clean for CLI / app-quit)
- `preToolUse` (matcher `Shell`): rewrites the git commit / `gh pr create` command in place to inject the Confab link (65aq)
- `postToolUse` (matcher `Shell`): links the resulting commit / PR URL back to the session

`hooks.json` is plain JSON (`{"version":1,"hooks":{"<event>":[{"command","type","matcher"?}]}}`); the installer merges into the `hooks` object per event, preserving user-authored hooks and unknown top-level keys. The tool-use events carry an optional per-entry `matcher:"Shell"`. No `stop` (fires per turn); daemon shutdown stays parent-PID driven with `sessionEnd` as a clean signal. Cursor is auto-detected by `provider.DetectInstalled` (`cursor-agent` on PATH **or** a present `~/.cursor` state dir, so IDE-only installs are covered), so bare `confab setup` wires it alongside the other providers; `--provider cursor` still scopes setup to Cursor only.

GitHub commit/PR linking is wired for Cursor (65aq). Unlike Claude/Codex (which deny + instruct the agent to add the link), Cursor's `preToolUse` rewrites the Shell command in place via `updated_input` (`--trailer "Confab-Link: <url>"` for git commit; the `📝 [Confab link](<url>)` line in the PR `--body` for `gh pr create`) — a Cursor-native, no-round-trip injection confirmed by a live spike. `postToolUse` reads `tool_output.{output,exitCode}` (Cursor's structured shell result), skips on non-zero exit, and links the PR URL (from the output text) / commit URL (full SHA re-derived via `git rev-parse`). Both paths reuse the provider-agnostic `/github-links` endpoint — no backend change. Handlers: `cmd/hook_tooluse_cursor.go` (dispatched from `hook_pretooluse.go`/`hook_posttooluse.go` on `provider.NameCursor`).

Cursor reuses the Claude **file-first** daemon lifecycle (kata mpys), so the lifecycle handlers in `cmd/` need almost no Cursor-specific code. `sessionStart` flows through the shared `buildStandardLaunchArgs` path: Cursor's `transcript_path` is `null` at sessionStart, but `Cursor.ParseSessionHook` derives it (`<state>/projects/<sanitized-workspace>/agent-transcripts/<id>/<id>.jsonl`), and validates it — a payload with neither a path nor a workspace root is a parse error (every file-based `ParseSessionHook` returns a usable path or an error, kata sw2j) — and the daemon runs the same generic file-watch + parent-PID path Claude uses (no OpenCode-style collector/materializer, no `daemon.go` branch). `sessionEnd` goes through the single provider-driven session-end handler (`cmd/hook_sessionend.go`, kata 3gdk): `Cursor.ParseSessionEnd` reads the strict `CursorHookInput` (populated `transcript_path` required and validated), its `reason` (`completed|aborted|error|window_close|user_close`) is forwarded to the backend as a session_end event, and the daemon is stopped via `StopDaemonForProvider(p.Name(), ...)` under the `cursor` namespace. Shutdown is **hybrid**: CLI `sessionEnd` is reliable, but the IDE only fires it on window/app close (not per chat-tab — kata 6kys), so the daemon's parent-PID liveness on the shared, long-lived `Cursor.app` is the primary IDE shutdown. Consequence: a long IDE session with several chats keeps per-session daemons alive (still syncing incrementally) until the window closes. Cursor's transcript also omits tool **results** (only prompts, assistant text, and tool *calls* are written to the JSONL — kata 6kys §7), so synced Cursor sessions show no tool outputs.

Cursor **subagent** transcripts (kata 2brd, T6) live beside the root at `<root-dir>/subagents/<subagent-id>.jsonl` (i.e. `filepath.Dir(rootTranscript)/subagents/`, a sibling of the root file — NOT the Claude-shaped `<session-id>/subagents`). `Cursor.DiscoverDescendants` (`pkg/provider/cursor_subagents.go`) scans that dir each `SyncAll` cycle and registers every `*.jsonl` as an **ungated** `file_type=agent` sidechain (backend `file_name = subagents/<id>.jsonl`, forward slashes), reusing the ordinary incremental/redacted chunk path. Ungated because the backend accepts `file_type=agent` universally — no capability flag (unlike Claude's workflow files). To reach Cursor's layout it type-asserts the registrar (the engine's `*FileTracker`) to `WorkflowRegistrar` + the new `RootTranscriptProvider` (`RootTranscriptPath()`), deliberately bypassing `WorkflowRegistrar.SubagentsDir()`. No daemon suppression is needed: Cursor subagents fire dedicated `subagentStart`/`subagentStop` hooks (never `sessionStart`), so only the root spawns a daemon and the one daemon captures the whole tree.

OpenCode has no settings/config hook system. Instead, `confab setup` installs a TypeScript plugin into `~/.config/opencode/plugins/` (see `pkg/provider/opencode.go` `InstallHooks`) that drives the daemon lifecycle: `session.created` → `session-start`, `dispose` → `session-end`. See the OpenCode provider differences above for the full lifecycle and shutdown behavior.

## Skills

Confabulous Code installs bundled skills for every configured provider: Claude Code uses `~/.claude/skills/`, Codex uses `~/.codex/skills/`, OpenCode uses `~/.config/opencode/skills/`, and Cursor uses `~/.cursor/skills/`.
- `/retro`: Review and discuss session transcripts — user types `/retro <session-id> [question]`, the harness fetches the condensed transcript via `confab retro` (files only), and engages in discussion about the session. For tool inputs/outputs it reads the local raw JSONL (Claude: `<config dir>/projects/**`, Codex: `<codex dir>/sessions/**` rollouts; Cursor/OpenCode have no local lookup) or else runs `confab session download` on demand (kata jvwq).

Skills use lazy disclosure (kata 9298): the installed `SKILL.md` is a stub telling the agent to run `confab skills show <name> --provider <p>`, which prints the full instructions (`config.BundledSkillPayload`), so they always match the binary. Every provider's SessionStart refreshes the stub (Claude into the session's own config dir), writing nothing when it is already current and backing up a differing file to `SKILL.md.bak`. There is no announcement on install.

Skills are managed separately from hooks: `confab skills add/remove/show` (vs `confab hooks add/remove`).

## Releasing

Tag and push — GoReleaser handles the rest. See [RELEASING.md](RELEASING.md) for details.

```bash
git tag v0.X.Y
git push origin v0.X.Y
```

## Testing Notes

- Integration tests in `pkg/daemon/integration_test.go` test the full sync lifecycle
- Use `CONFAB_CLAUDE_DIR` / `CONFAB_CODEX_DIR` env vars to override Claude / Codex state directories for testing

## Development Practices

Priorities in order: **simplicity**, **correctness**, **efficiency**.

### Quality Standards

This is software that runs on user machines. Users trust us with their local environment. This demands high quality:

- **No "negligible" race conditions**: A 100ms race window is not acceptable. Race conditions erode trust and are difficult to debug when they manifest in the field.
- **No "unlikely" bugs**: If a code path can fail, assume it will. Users encounter edge cases we don't anticipate.
- **Updates are costly**: Patches require users to update. Getting it right the first time is far better than shipping fixes. Think through failure modes carefully before implementing.
- **Correctness over cleverness**: A simple, obviously correct solution beats an elegant but subtle one.

### AI provider wire formats

Before adding or changing a struct that decodes Claude Code / Codex payloads (hook stdin, transcript JSONL, rollout JSONL), verify the shape — don't assume. Sources: official docs, real local samples under `~/.claude` / `~/.codex`, and upstream source (Codex is open source at `openai/codex`). Same field name across providers is not the same shape; if upstream declares `any` / `true` / `oneOf`, use `json.RawMessage` or `any`, not `map[string]any`.

### Code Hygiene

- **DRY**: Extract shared logic into reusable functions. Check for existing utilities before adding new code.
- **Follow established patterns**: When adding a new feature, look for comparable existing features and follow their structure. For example, when adding a new hook type, check how existing hooks handle: installation/uninstallation, status checking, setup integration, and command registration. Consider whether each pattern must be propagated to maintain consistency.
- **TDD**: Write tests first. Run tests frequently during development.
- **High test coverage**: Unit tests for all packages, integration tests for cross-package workflows, end-to-end tests for CLI commands.
- **Post-change review**: After completing a batch of changes, always perform a detailed review. Run static analysis before committing:
  ```bash
  ~/go/bin/staticcheck ./...      # Static analysis
  ~/go/bin/deadcode -test ./...   # Find unused code (including test files)
  gofmt -l $(git ls-files '*.go') # Must print nothing (CI enforces it)
  ```
- **Clean migrations**: When moving or refactoring code, complete the migration fully. Do not leave duplicate code with deprecation comments "for backwards compatibility." Update all callers (including tests) to use the new location immediately. Stale duplicates cause maintenance burden and inevitably diverge.
- **Product name**: user-facing prose (help text, banners, hook messages shown to the agent, docs) calls the product "Confabulous Code". Keep `confab` for the binary, command names, paths, env vars and config keys, and keep the `Confab-Link:` commit trailer and the `📝 [Confab link](…)` PR body label unchanged (kata y7wh). The `# >>> confab codex hooks >>>` / `# <<< confab codex hooks <<<` marker comments are no longer written; their exact text is only recognised so old ones can be removed (kata cd4q). `cmd/branding_test.go` guards the cobra help text.
- **Keep documentation up to date**: When changing code, update the corresponding package README (`cmd/README.md`, `pkg/<package>/README.md`). Key things to keep current: file lists, exported API descriptions, invariants, dependency lists, and extension checklists. If a change spans multiple packages, also check `pkg/README.md` (dependency map) and `CLAUDE.md` (architecture overview). Documentation that contradicts the code is worse than no documentation.

<!-- BEGIN KATA (managed by `kata init --with-agents`) -->
## kata issue tracker

This project uses [kata](https://github.com/kenn-io/kata) as its shared issue
ledger. Run `kata quickstart` at the start of each session for the full agent
contract. The short version:

- Search before creating: `kata search "<keywords>" --agent`.
- Prefer updating existing issues over duplicates (`kata comment`, `kata label add`, `kata edit`).
- Default to `--agent` for ordinary reads and mutations; use `--json` only when a script needs structured data.
- Close only verified work: `kata close <ref> --done --message "<scope + verification>" --commit <sha>`.
- If work is incomplete, label `needs-review` and comment what remains rather than closing.
- Never `kata delete` or `kata purge` without explicit user authorization.
<!-- END KATA -->
