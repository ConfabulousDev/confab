# cmd/

CLI command layer built on [Cobra](https://github.com/spf13/cobra). Each file defines one or more commands and registers them via `init()`.

## Files

| File | Role |
|------|------|
| `root.go` | Root command, persistent pre/post hooks, logger init. `Execute` → `run(args, stderr) int` is the single place a command error is printed, as one `Error: <msg>` line (exit 1); `rootCmd.SilenceErrors` stops cobra printing it a second time (kata 408z). Usage still prints for flag/arg errors unless a command sets `SilenceUsage`. |
| `helpers.go` | Shared command helpers for authenticated HTTP clients and session API error translation. `newAuthedClient()` (default binding) → `newAuthedClientForBinding(Binding)` → `clientForFlags(provider, configDir)` resolves the retrieval commands' `--provider`/`--config-dir` binding selection (kata szwk). `withSetupHint(err, provider, configDir)` annotates `config.ErrNoBinding` with the exact `confab setup` remediation command — shared by `clientForFlags` and `save`'s `resolveSaveContext` (kata z0rt). |
| `hook.go` | Parent command for hook handlers (`confab hook <type>`). Its `init` wraps every hook subcommand's `RunE` with `gateOnSyncDisabled` (kata 2n1f): while `sync_disabled` is set, each handler drains stdin and exits 0 with **no stdout** (the neutral response for every provider). A config read error counts as enabled. The daemon-mode path (`--daemon-data`) is not gated; the daemon checks the flag itself. `sync start/stop` call the wrapped `RunE`, so they are gated too. |
| `hook_sessionstart.go` | `session-start` hook: spawns sync daemon. Provider-agnostic — selects via `--provider` flag and routes every provider, OpenCode included, through `buildStandardLaunchArgs` (`p.ParseSessionHook` → `WalkUpToRoot` → `configDirForHook`). No provider-name branches (kata sw2j). |
| `hook_sessionend.go` | `session-end` hook: stops sync daemon. One provider-driven handler (`sessionEndFromReader(r, w)`, kata 3gdk) with no provider-name branches: `provider.Get(--provider)` → `p.ParseSessionEnd` → `daemon.StopDaemonForProvider(p.Name(), end.ExternalID, end.Event)`, then `p.WriteHookResponse(w, …)` on every path (Claude JSON, Cursor `{}`, OpenCode nothing). Claude forwards its six session fields as the session_end event, Cursor its `reason` (empty cwd/permission_mode), OpenCode sends none (its plugin fires this on `dispose`). Codex shutdown is parent-PID driven: `Codex.ParseSessionEnd` returns an error wrapping `provider.ErrSessionEndNotUsed`, which the handler returns with empty stdout. For Cursor the CLI `sessionEnd` is reliable, but the IDE only fires it on window/app close (not per chat-tab) — so the daemon's parent-PID liveness on `Cursor.app` is the primary IDE shutdown, with `sessionEnd` a clean bonus (kata 6kys). |
| `hook_pretooluse.go` | `pre-tool-use` hook: injects Confab links into git commits and PRs (Claude/Codex deny+instruct; dispatches Cursor to `hook_tooluse_cursor.go`) |
| `hook_posttooluse.go` | `post-tool-use` hook: links GitHub artifacts to Confabulous Code sessions (dispatches Cursor to `hook_tooluse_cursor.go`). `linkShellResult` is the shell-command flow shared with Cursor: PR creation → link the PR URL from the output; commit, or push without PR creation → link the HEAD commit on success. Callers pass the provider-specific PR-URL and success checks as closures |
| `hook_userpromptsubmit.go` | `user-prompt-submit` hook: ensures daemon is running. Builds its launch with `buildStandardLaunchArgs(provider.ClaudeCode{}, r)`, the same as SessionStart, so `transcript_path` is validated identically (kata zeqq) |
| `hook_tooluse_input.go` | `readToolUseHookInput()` adapter mapping `ClaudeHookInput` / `CodexHookInput` into a shared `toolUseHookInput` shape for the pre/post-tool-use handlers |
| `hook_tooluse_cursor.go` | Cursor pre/post-tool-use handlers (65aq). `handlePreToolUseCursor` rewrites the Shell command in place via `updated_input` (`--trailer "Confab-Link: <url>"` for git commit; the `📝 [Confab link](<url>)` line in the PR `--body` for `gh pr create`) and returns `CursorToolUseResponse{permission, updated_input}` — a Cursor-native injection rather than Claude/Codex's deny+instruct. `handlePostToolUseCursor` reads `tool_output.{output,exitCode}` and hands it to `linkShellResult`: it skips on non-zero exit, and links the PR URL (from the output) / commit URL (full SHA re-derived via `git rev-parse`, like Claude/Codex). |
| `hooks.go` | `confab hooks add/remove` — install/uninstall hooks. `--provider` defaults to "" (kata m9mb): `add` auto-detects installed providers, `remove` covers all providers; an explicit `--provider` scopes to one. Resolves targets via the shared `detectedOrNamedProviders`/`allOrNamedProviders` helpers (also used by `skills.go`). |
| `sync.go` | `confab sync start/stop/status` — daemon management |
| `spawn.go` | Generic `maybeSpawnDaemon(p, *daemonLaunchInput)` — single dispatch for Claude, Codex, OpenCode, and Cursor daemon spawn. `daemonLaunchInput` is the canonical wire format between the hook and the freshly-spawned daemon process: `Provider` + an untagged embedded `provider.SessionStart` + `ConfigDir`, encoding to the same eight flat JSON keys as before kata sw2j (pinned old↔new by `spawn_wire_test.go`, since an auto-update can make an old hook spawn a new daemon). For OpenCode, `TranscriptPath` is empty at spawn time — the daemon's collector materializes the transcript from the local SQLite DB. For Cursor, `Model` carries the session's LLM model from the `sessionStart` payload (`SessionStart.Model`, filled by `Cursor.ParseSessionHook`); the daemon forwards it to the engine, which stamps it onto transcript chunk metadata (spm9). |
| `login.go` | Device code auth flow and API key login |
| `logout.go` | Clear stored credentials |
| `disable.go` | `confab disable` (kata 2n1f): sets `sync_disabled` **first**, then `daemon.StopAllDaemons` (SIGTERM, wait `shutdownTimeout`+5s, SIGKILL stragglers) and prints a summary. Idempotent. `runDisable` is shared with `uninstall`. |
| `enable.go` | `confab enable`: clears `sync_disabled`. Starts no daemon; the next session-start / user-prompt-submit hook does. Idempotent. |
| `uninstall.go` | `confab uninstall` (kata 2n1f): lists what it will change, asks y/N (`--yes` skips; with no TTY and no `--yes` it refuses), then `runDisable` + `UninstallHooks`/`UninstallSkills` for every provider's default dir **and** every bound Claude `--config-dir` (a missing bound dir is noted, not an error). Continues past failures and exits non-zero if any failed. Lists `.confab-backup-*` files (`hookconfig.ListBackups`) without deleting them and prints the `rm` command for the binary. Keeps `~/.confab`. |
| `setup.go` | One-command setup: auth + hooks + bundled skills. Bare `confab setup --backend-url ...` auto-detects every provider whose CLI is on `PATH` **or** whose state/config dir is present (via `provider.DetectInstalled`, CF-572 — covers desktop-app installs) and installs hooks/skills for each. `--provider X` overrides to single-provider mode (`claude-code`, `codex`, `opencode`, or `cursor`). Cursor is now in `provider.DetectInstalled` (kata r5mg — `cursor-agent` on PATH or a present `~/.cursor` state dir, so IDE-only installs count), so bare `setup` configures it alongside the others; `--provider cursor` still scopes setup to Cursor only. `--config-dir <dir>` (requires `--provider`; claude-code only for now, kata hpec) installs into a non-default provider config dir and writes the backend creds to that `(provider, dir)` binding instead of the global top-level config — `setup --config-dir C1 --backend-url B1` then `--config-dir C2 --backend-url B2` route C1→B1 and C2→B2. Passing the default dir explicitly collapses to the global config. Best-effort across providers: per-provider failure is reported in a summary but doesn't abort the loop. Per provider, hooks that are already installed are left alone (`hooks already installed (no changes)`), unless the provider implements `provider.HookRefresher` and reports them outdated, in which case they are refreshed in place (`hooks updated`). Only Codex does today (kata cd4q), so re-running `confab setup` is how a Codex install picks up a changed matcher, status message, trust hash or binary path. |
| `status.go` | Show backend auth + per-provider hook/skill state for every supported provider (iterates `provider.OrderedNames()`). No `--provider` flag — output always covers all providers. A provider is "present" when its CLI is on `PATH` **or** its state/config dir exists (CF-572); the CLI line notes `(state dir present)` for desktop-only installs. No orphan-hook detection: installed hooks live inside the state dir, so `IsHooksInstalled ⟹ StateDirPresent` and an "orphaned" state is unreachable. For a provider implementing `provider.HookRefresher` (Codex), installed hooks that differ from what this binary would write are shown as `Installed, but outdated (run 'confab setup' to update)`; `status` itself never writes. |
| `list.go` | List sessions (kata dnat). Local sessions come from `provider.Provider.ScanSessions`; `--provider` is optional, and without it `scanLocalSessions` scans every `provider.DetectInstalled()` provider, turning a provider's scan error into one `warning: skipping <provider>: <err>` stderr line (a named `--provider` keeps the hard error). By default `joinSessions` full-outer-joins them with the default backend's sessions (`fetchOwnedSessions`, `list_backend.go`) on `(provider, external_id)`: columns `PROVIDER \| LOCAL ID \| CONFAB ID \| TITLE \| LAST ACTIVITY`, a matched row takes the backend title when set and the later activity time, rows sort by activity. If the backend is unusable (not logged in, HTTP/network error, `session_list` capability missing) it prints one `backend sessions unavailable (<reason>); showing local only` stderr line and lists local rows with CONFAB ID blank, exit 0. `--local` skips the backend and the CONFAB ID column. `--since/-s <N>w|d|h|m` (`parseSince`, kata ggmt) filters local file mtimes and is sent to the backend as an RFC3339 `since`, so the join is approximate: a backend copy older than the window is not fetched. `shortSessionID(provider, id)` gives the LOCAL ID prefix (claude-code/cursor 8, codex 12, opencode 20; `localIDWidths`) and `shortConfabID` the 8-char CONFAB ID prefix, both with no `...`; `--wide` shows full IDs and a 120-rune title cap (50 otherwise). Column widths follow the widest value. The save hint names `--provider <name>` (the literal `<name>` when `--provider` is omitted), since `save` requires it (kata z0rt, m9mb, ggmt). OpenCode is supported offline (kata t6d5): `Opencode.ScanSessions` enumerates root sessions from the local SQLite DB, with the TITLE column populated from each session's first user message (a bounded per-session secondary read; OpenCode has no summary). |
| `list_backend.go` | `fetchOwnedSessions` for `confab list`: authenticates with the default config, probes `GET /api/v1/capabilities` through `pkgsync.Client.Capabilities` (a 404 or a false `session_list` is `errSessionListUnsupported`), then pages `GET /api/v1/sessions/owned` (confab-web e6e0) at `limit=500` with optional `provider`/`since`, following `next_cursor` and failing on a missing or repeated cursor rather than looping. |
| `list_utils.go` | `--since` parsing (`parseSince`), session filtering — fully provider-agnostic |
| `save.go` | Manual session upload by ID (dispatches through `provider.Provider.FindSessionByID` + `DefaultCWD`). `--provider` is **required** (kata m9mb — no claude-code default; cobra errors if omitted). After each session's ✓ / `Error uploading` line it prints `⚠ N file(s) on the backend weren't found locally and weren't updated: <names>` (stdout) when the engine's `UnmatchedBackendFiles()` is non-empty — filled even when `SyncAll` errors; that warning alone still exits 0 (kata 38mv). Per-session failures (ID not found, upload error) print to stderr and make `save` exit non-zero with `N of M session(s) failed to save` after every ID has been attempted (kata 89e5); `RunE` sets `SilenceUsage` so a runtime failure prints that single `Error: N of M session(s) failed to save` line (via `Execute`) without cobra's usage dump (flag/arg errors still show usage). `resolveSaveContext(provider, configDir)` resolves the backend upload config + discovery provider: `--config-dir` (requires `--provider`; claude-code only via `GetWithDir`) routes the upload to that `(provider, dir)` binding's backend and discovers locally under the custom dir (kata z0rt/hpec); with no `--config-dir` it's the unchanged default-binding path. OpenCode is supported offline (kata t6d5): `Opencode.FindSessionByID` resolves a (partial) id up to its root and materializes the root transcript on demand; `uploadSingleSession` then calls `setupOpencodeSaveEngine` (see `save_opencode.go`) so `engine.SyncAll`'s `DiscoverDescendants` materializes + registers every descendant as an agent sidechain — full parity with live capture. |
| `save_opencode.go` | OpenCode offline-save wiring (kata t6d5). `opencodeOfflineRegistrar` is the offline counterpart to the daemon's `opencodeRegistrar`: it satisfies `provider.OpencodeDescendantRegistrar` so the same `Opencode.DiscoverDescendants` seam drives descendant capture, but `RegisterOpencodeChild` materializes each child **synchronously** (one-shot `provider.MaterializeOpenCodeSession`) before registering it as a path-encoded agent sidechain — no background collector. A child with no complete message materializes no file and is skipped, not registered (kata azde), so it can't fail the save. Capability gating reuses the engine's cached `OpencodeChildFilesAllowed` (the `opencode_subagents` flag), so an old backend never receives unsupported files. `setupOpencodeSaveEngine` is a no-op for non-OpenCode providers. |
| `install.go` | Copy binary to `~/.local/bin/` |
| `update.go` | Check/install updates from GitHub Releases |
| `retro.go` | `confab retro` — fetch the condensed transcript for a retrospective (invoked by the /retro skill; hosts `condensedTranscriptPath`/`fetchCondensedTranscript`). It always writes `response.json` (`{"metadata": …}` only; the transcript isn't duplicated) and `transcript.xml` to a new `os.MkdirTemp("", "confab-retro-*")` dir or `--output-dir`, reports both paths on stderr and never writes data to stdout (kata 3gjw, jvwq). It fetches before creating the dir, so a failed fetch leaves nothing behind. No `--max-chars` (removed in jvwq; the backend's `max_chars` param remains for other clients). |
| `session.go` | Parent command for session subcommands (`confab session <cmd>`). Owns the persistent `--provider`/`--config-dir` binding-selection flags shared by all three subcommands (kata szwk). |
| `session_download.go` | `confab session download` — download raw JSONL transcript files from backend. `--output-dir` keeps each file name's relative subpath (OpenCode children, workflow journals and Cursor subagents nest), prints each written path with its file type on stderr, rejects unsafe names (`localFileName`: absolute, escaping or non-clean), writes through an `os.Root` so a symlink in the dir can't redirect a write outside it, and removes a file whose download failed (kata wvn0). |
| `session_list_files.go` | `confab session list-files` — list transcript file metadata for a session |
| `skills.go` | `confab skills add/remove/show` — `add`/`remove` install/uninstall the bundled skill stubs for supported providers. `add` defaults to detected providers; `remove` defaults to all supported provider dirs (now includes opencode — kata m9mb bug fix). Target resolution shares `detectedOrNamedProviders`/`allOrNamedProviders` with `hooks.go`. `show <name>` (kata 9298) prints a skill's full instructions (`config.BundledSkillPayload`) for `--provider`, which it requires; the installed stub tells the agent to run it. `show --config-dir <dir>` (kata jpdh; claude-code only, validated through `provider.GetWithDir`) renders the payload's `confab retro` and `confab session download` commands with the same `--provider`/`--config-dir`, so both target that dir's binding. `show` also passes the provider's `StateDir()` (the `--config-dir` override, or the `CONFAB_CLAUDE_DIR`/`CONFAB_CODEX_DIR`-aware default), which roots the payload's local raw-transcript glob (kata jvwq). A Claude stub carries its install dir as `--config-dir`. |
| `autoupdate.go` | Enable/disable auto-update |
| `version.go` | Print version info |
| `redaction.go` | Test redaction rules against a file |

## Command Tree

```
confab
├── hook
│   ├── session-start          (also: sync start)
│   ├── session-end            (also: sync stop)
│   ├── pre-tool-use
│   ├── post-tool-use
│   └── user-prompt-submit
├── sync
│   ├── start / stop
│   └── status
├── hooks
│   ├── add
│   └── remove
├── skills
│   ├── add
│   ├── remove
│   └── show <name>            (--provider required)
├── session
│   ├── download
│   └── list-files
├── retro
├── login / logout
├── setup                      (also clears sync_disabled)
├── enable / disable
├── uninstall
├── status
├── list
├── save
├── install
├── update
├── autoupdate [enable|disable]
├── version
└── redaction-test
```

## How to Extend

### Adding a new command

1. Create `cmd/<name>.go`
2. Define a `cobra.Command` with `Use`, `Short`, `RunE`
3. In `init()`, call `rootCmd.AddCommand(<name>Cmd)` (or attach to a parent command)
4. Register flags in `init()` via `<name>Cmd.Flags()`
5. Follow existing patterns — look at `save.go` for a simple example, `login.go` for a complex one

### Adding a new hook type

This is a cross-cutting change spanning multiple packages:

1. **`cmd/hook_<name>.go`** — Create hook handler. Read JSON from stdin via `p.ParseSessionHook(r)` (session hooks) or the provider's `ReadHookInput`, do work, write the response via `p.WriteHookResponse(w, ...)`.
2. **`pkg/hookconfig/{claude,codex}.go`** — Add `Install<Name>Hook()`, `Uninstall<Name>Hook()`, `Is<Name>HookInstalled()`. Wire them into the provider's `InstallHooks` / `UninstallHooks` / `IsHooksInstalled` in `pkg/provider/{claude,codex}.go`.
3. **`cmd/hooks.go`** — No change needed; `p.InstallHooks()` covers it.
4. **`cmd/status.go`** — No change needed; `p.IsHooksInstalled()` covers it. If an existing install must be upgraded in place when the hook's shape changes, implement `provider.HookRefresher` for that provider; `setup` and `status` pick it up through the shared `hooksOutdated` helper.
5. **`cmd/hook.go`** — Register the new hook command under `hookCmd`.

### Adding a new skill

1. **`pkg/config/skill_<name>.go`** — Add the stub and payload templates (see `pkg/config/README.md`).
2. **`pkg/config/bundled_skills.go`** — Add the skill to `bundledSkills` and `bundledSkillNames`.
3. **Provider methods** — `Provider.InstallSkills()` / `UninstallSkills()` / `IsSkillInstalled()` and `confab skills show` pick up the bundled registry automatically.

## Invariants

- **All `io.ReadAll` calls must be bounded.** `login.go` and other commands that read HTTP responses or stdin use `io.LimitReader` to prevent memory exhaustion. Never use unbounded `io.ReadAll` on external input.
- **Environment variable duration overrides are capped.** `hook_sessionstart.go` caps env var durations (e.g., sync interval) to prevent abuse via unreasonable values.
- **Tar extraction in `update.go` has size and path limits.** Extracted files are bounded to prevent zip-bomb attacks, and paths are validated to prevent directory traversal.
- **Hook commands must read JSON from stdin and complete quickly.** Claude Code blocks waiting for hook responses. Long-running work must be delegated (e.g., daemon spawn).
- **Hook commands must not write to stdout except for `ClaudeHookResponse` JSON.** Claude Code parses stdout as the hook response. Use stderr for status messages.
- **Session-start hooks parse stdin via `p.ParseSessionHook(r)`.** Returns the concrete, provider-normalized `provider.SessionStart`. Claude, Codex and Cursor return a validated, non-empty `TranscriptPath` or an error (a parse-time postcondition, so `maybeSpawnDaemon` has no transcript-path check); OpenCode returns an empty path.
- **Hooks no-op while sync is disabled.** Never add a hook subcommand without adding it to the gate list in `hook.go`; `TestEveryHookIsSilentNoopWhileDisabled` fails on a sixth subcommand. Manual commands (`save`, `session …`, `retro`) are deliberately not gated.
- **Hook handlers must always output valid JSON**, even on error. An error should produce a response with `continue: true` rather than crashing with no output.
- **Commands use `RunE` (not `Run`)** to return errors. `Execute` prints a returned error once (`Error: <msg>`) and exits 1; cobra itself is silenced at the root, so a command must not print the error it returns. Set `SilenceUsage` in `RunE` when a runtime failure should not dump usage: `save` (kata 89e5) and the retrieval commands `retro`, `session download`/`list-files` (kata 3gjw) do, so e.g. an unknown session prints one `Error: session not found` line.

## Design Decisions

**Hooks are thin wrappers.** Hook command files read stdin, call into `pkg/` packages, and write the response. Business logic lives in the packages, not in command handlers. This keeps hooks testable and the command layer simple.

**`hook.go` dispatches vs. separate binaries.** All hooks go through a single `confab hook <type>` command rather than separate binaries. This simplifies installation (one binary) and hook management (consistent command pattern).

**`spawn.go` uses `exec.Command` with `Setpgid`.** The daemon must outlive the hook command. `Setpgid: true` creates a new process group so the daemon isn't killed when the hook exits.

**`maybeSpawnDaemon(p, *daemonLaunchInput)` is generic over the provider.** Both `session-start` and `user-prompt-submit` call it. The function asks the provider's `ShouldSpawnForInput` gate, checks for an already-running daemon via `daemon.LoadStateForProvider` (calling `p.OnAlreadyRunning(externalID)` when the gate fires — OpenCode logs a Warn for multi-process resume, Claude/Codex no-op), prefers the launch input's `ParentPID` if non-zero (plugin-authoritative for OpenCode) and otherwise falls back to `p.FindParentPID()`. The walk runs regardless for observability — a Warn logs when plugin and walk disagree so production drift is visible (CF-549 M1). The gate receives `launch.SessionStart`, after `buildStandardLaunchArgs` has applied any `WalkUpToRoot` rewrite, so Codex inspects the root's rollout.

**OpenCode resume path lives in `Opencode.ParseSessionHook`.** OpenCode goes through the same `buildStandardLaunchArgs` as every provider. On `session.created`, `cwd` is inline and parsing is a straight copy. On a reconcile event (`session.status`/`updated`/`compacted`/`error`), `cwd` is empty and the parser reads `directory` + `parent_id` from OpenCode's SQLite via `provider.OpenCodeDBReader.ReadSessionInfo` with a 2-second context bound. If the lookup errors, a Warn is logged and the launch proceeds with empty defaults; if the row is absent (`sql.ErrNoRows`), the launch proceeds with empty defaults and a non-empty inline `parent_id` is preserved so subagent suppression still fires (CF-549). The payload's `parent_pid` reaches `launch.ParentPID` through the same path.

**Reaper fires on every session-start.** `sessionStartFromReader` launches `daemon.ReapStaleStates()` in a goroutine so cleanup of state files left by crashed/killed daemons is opportunistic and non-blocking. Provider-agnostic; failures are debug-level.

**SessionStart routes every firing through `p.WalkUpToRoot`.** Identity for Claude; thread-edge walk for Codex. For Codex, every subagent SessionStart that lands in an already-running root tree becomes a no-op via state-file dedup. `confab save --provider codex <subagent-uuid>` performs the same walk-up so manual saves of any UUID in a tree always sync the whole tree.

**SessionStart refreshes bundled skills for every provider (kata 9298).** After parsing the hook input, `sessionStartFromReader` calls `refreshSkills`, which runs `InstallSkills()` on `provider.GetWithDir(p, launch.ConfigDir)`: for Claude that is the session's own config dir (derived from `transcript_path` when bindings exist), for the others the default dir. It runs even when the input doesn't parse (falling back to the default dir), is silent (no `systemMessage`), and only logs a Warn on failure. Because the installed file is a stub that runs `confab skills show`, the instructions follow the binary; the refresh only rewrites a stub that differs (and writes nothing when it's current). A Claude stub bakes in the dir it is installed into (kata jpdh), so a refresh in a bound dir also brings that dir's stub up to date with its `--config-dir`.

**`list`, `save` route discovery through the `Provider` interface (CF-398).** Adding a new provider requires only `pkg/provider/<name>.go` + `<name>_discovery.go` — no changes in `cmd/`. `list`/`save` now **require** an explicit `--provider` (kata m9mb — no claude-code flag default). The machine-invoked `hook` command keeps a claude-code back-compat default (`cmd/hook.go`); `list` names every provider the same way in its save hint, with no provider special-cased (kata z0rt, ggmt).

**Pre/PostToolUse hook handlers route by `--provider`.** `cmd/hook_pretooluse.go` and `cmd/hook_posttooluse.go` resolve the provider via `resolveCommitLinkingProvider()` (normalizes the flag and gates on `Provider.SupportsCommitLinking()`). **Cursor takes its own path** (`p.Name()==NameCursor` → `handlePreToolUseCursor`/`handlePostToolUseCursor` in `hook_tooluse_cursor.go`) because its response shape (`permission`/`updated_input` rewrite) and postToolUse payload (`tool_output` is a `{output,exitCode}` object) differ from Claude/Codex; see the file row above. Claude/Codex read hook input through `cmd/hook_tooluse_input.go`'s `readToolUseHookInput()` adapter that maps either `ClaudeHookInput` or `CodexHookInput` into a shared `toolUseHookInput` shape, and deny+instruct. `getConfabSessionID(p, sessionID)` tries the firing UUID's daemon state first and walks up via `p.WalkUpToRoot` on miss — identity for Claude/Cursor, SQLite walk for Codex (so subagent-initiated commits/PRs link to the root session). Every provider's pre and post handlers share the same steps (kata pd7j): `resolveSessionLink` (session ID plus binding-aware upload config; pre uses `resolveSessionURL`, which adds the session URL), `classifyLinkCommand` (commit vs PR creation, earlier match wins, so a commit whose message mentions PR creation is a commit and a commit-then-PR chain links only the commit, on both sides) and `commandContainsConfabLink(command, sessionURL)`. They never write to stdout; each handler still writes its own response. `hook_userpromptsubmit.go` remains hard-bound to `provider.ClaudeCode{}`: Codex's daemon liveness is parent-PID monitored, so the teleport case UserPromptSubmit addresses doesn't apply.

**Per-(provider, config dir) backend resolution is runtime-derived, not embedded (kata hpec).** Installed hook commands are byte-identical regardless of config dir. At runtime `configDirForHook(provider, transcriptPath)` (in `hook_sessionstart.go`) resolves which backend a Claude session belongs to: it **short-circuits to `""`** (the global/default binding) when `config.HasBindings` is false — so pure single-dir users run an unchanged path — otherwise it derives the config dir from `transcriptPath` via `ClaudeCode.ConfigDirFromTranscript` (failure also falls back to default). SessionStart/UserPromptSubmit both build their launch with `buildStandardLaunchArgs` (kata zeqq), which validates `transcript_path` and threads the derived dir into the daemon launch (`daemonLaunchInput.ConfigDir`); Pre/PostToolUse use `uploadConfigForHook(p, transcriptPath)` → `provider.BindingFor` → `config.GetUploadConfigFor` so commit/PR links use the session's own backend. A derived custom dir with no stored binding returns `ErrNoBinding` (link/sync skipped, never the default backend). Non-Claude providers always resolve to the default binding (their `--config-dir` support is a fast-follow). SessionStart, UserPromptSubmit and SessionEnd reach this for a bound dir outside `~/.claude` because Claude's `transcript_path` guard also accepts every bound dir's `projects/` (kata 1bam); see `hook_bound_dir_test.go`.

**OpenCode lifecycle is plugin-driven; data sync is the daemon's job.** OpenCode has no settings/config hook system, so `confab setup` installs a TS plugin into `~/.config/opencode/plugins/`. The plugin only fires `confab hook session-start` / `session-end --provider opencode` for lifecycle; it never streams transcript data. The spawned daemon's collector reads OpenCode's local SQLite DB and materializes a transcript file. Offline discovery (`list`/`save`) is also supported (kata t6d5): instead of an on-disk transcript, `ScanSessions` enumerates root sessions straight from the SQLite DB, and `save` materializes the root (and its descendant tree, as agent sidechains) on demand before uploading through the ordinary file-sync engine.

**Cursor reuses the Claude file-first lifecycle with a hybrid shutdown (kata mpys/6kys).** SessionStart needs no `cmd/` cursor branch: Cursor's `transcript_path` is `null` at sessionStart, but `Cursor.ParseSessionHook` derives it from `workspace_roots[0]` + `session_id`, so the standard `buildStandardLaunchArgs` path gets a non-empty path. The parser validates whatever path it returns (explicit or derived) and rejects an invalid one or a payload with neither a path nor a workspace root, so no daemon spawns on it (kata zeqq; a parse-time postcondition since kata sw2j). The hook logs `Error reading cursor hook input: …`, still writes `{}`, and exits 0. The daemon then runs the same file-watch path as Claude (`waitForTranscript` handles the file lagging sessionStart; no OpenCode-style collector). SessionEnd needs no cursor branch either: the single handler stops the daemon under the resolved provider's own namespace (`cursor`), with `Cursor.ParseSessionEnd` requiring and validating the populated `transcript_path` (kata 3gdk). Shutdown is **hybrid**: CLI `sessionEnd` is reliable, but the IDE only fires it on window/app close (not per chat-tab), so the daemon's generic parent-PID liveness on the shared, long-lived `Cursor.app` is the primary IDE shutdown. Caveat: a long IDE session with multiple chats keeps per-session daemons alive (syncing incrementally) until window close.

**Backend session commands share auth/client setup.** `helpers.go` owns the repeated auth + `pkg/http.NewClient` path and the common "session not found" translation for session fetch/list/download commands. Keep endpoint-specific behavior in the command files, not in the helper.

**Retrieval commands honor per-(provider, config-dir) backends (kata szwk).** `session download`/`list-files` (persistent flags on `sessionCmd`) and `retro` (its own flags) accept `--provider` + `--config-dir` to target a session living on a non-default binding. All three resolve through one path: `clientForFlags(provider, configDir)` → `provider.BindingFor` → `config.EnsureAuthenticatedFor` (via `newAuthedClientForBinding`). With both flags empty the path is byte-identical to before (default/top-level binding), so single-backend users see no change. `--config-dir` requires `--provider` (mirrors `setup`); a binding with no stored credentials surfaces `config.ErrNoBinding` with an actionable "run 'confab setup …'" message (via `withSetupHint`) — it never falls back to the default backend (leak-free, matching the daemon/hook path).

**`save` honors per-(provider, config-dir) backends too (kata z0rt).** `confab save <id> --provider claude-code --config-dir C1` uploads into the C1 binding's backend. `resolveSaveContext` mirrors the retrieval path for backend resolution (`provider.BindingFor` → `config.EnsureAuthenticatedFor` → `withSetupHint`) but additionally returns the *discovery* provider via `provider.GetWithDir(name, configDir)` — claude-code-only, so a non-claude `--config-dir` errors rather than routing the backend correctly while discovering against the wrong dir. With no `--config-dir` it's the unchanged `config.EnsureAuthenticated()` default-binding path. `list` stays local-only (no backend call); only its provider coverage and output hints were fixed.

**Testable function pattern.** Hook handlers extract core logic into functions that take `io.Reader`/`io.Writer` parameters (e.g., `sessionStartFromReader(r io.Reader, w io.Writer)`). Tests call these directly without needing stdin/stdout. Some functions use overridable function variables (e.g., `spawnDaemonFunc`) for test injection.

## Testing

```bash
go test ./cmd/...
```

Tests use the `io.Reader`/`io.Writer` pattern and function variable overrides to test hook behavior without actual process spawning or stdin/stdout.

## Dependencies

**Uses:** all `pkg/` packages

**Used by:** `main.go` (calls `cmd.Execute()`)
