# pkg/daemon

Background sync daemon for provider transcripts: Claude Code transcript JSONL, Codex rollout JSONL, Cursor transcript JSONL, or an OpenCode session materialized from its local SQLite DB. One daemon runs per active Claude session, Codex root tree, Cursor session, or OpenCode root session.

## Files

| File | Role |
|------|------|
| `daemon.go` | `Daemon` struct, `Run` loop, sync cycles, shutdown, inbox I/O, parent monitoring. Parent-PID liveness lives in a dedicated `monitorParent` goroutine that ticks at `parentCheckInterval` (5s; `var` so tests can override) and closes `parentDeathCh` on death; the main loop's `select` drains that and shuts down with reason `"parent process exited"`. The goroutine runs under a `context.WithCancel(ctx)` deferred-cancel so it exits on every `Run()` return path, not just when the caller's ctx cancels. For OpenCode (`d.providerName == provider.NameOpencode`) also derives the materialized transcript path (before the first state save, so `confab sync status` shows it; kata tfq0) and starts/stops the root `provider.OpenCodeCollector` goroutine (backed by `provider.OpenCodeDBReader`). Holds the shared `dbReader`, `childCollectorBase` context, `childCollectorCancel`, and the `childCollectorsMu`-guarded `childCollectors` map (child id → done channel), `childCollectorsStopped` flag and `lateChildDeadline` used by the CF-538 subagent sidechain logic in `opencode_children.go`. Carries `configDir` (from `Config.ConfigDir`, set by the SessionStart hook); `binding()` resolves it via `provider.BindingFor(providerName, configDir)` and `tryInit` reads the backend via `config.EnsureAuthenticatedFor`, so a custom config dir syncs to its own backend (kata hpec) — a missing binding surfaces as not-authenticated (retry; never falls back to the default backend). Also carries `model` (from `Config.Model`, Cursor only — sourced from the `sessionStart` hook) and forwards it to `EngineConfig.Model`, which stamps it onto transcript chunk metadata (spm9). Shutdown logs `Final state:` per tracked file plus one `Final state: file=<name> not found locally` line per `engine.UnmatchedBackendFiles()` entry (kata 38mv). |
| `opencode_children.go` | CF-538 OpenCode subagent sidechain capture: `opencodeRegistrar` (the `provider.OpencodeDescendantRegistrar` implementation injected via `engine.SetDescendantRegistrar`), `ensureChildMaterialized` (idempotent: a synchronous first reconcile bounded by `childPrimeTimeout`, then a collector goroutine under the daemon's `childCollectorBase` context; after stop, a one-shot reconcile and no goroutine), `stopChildCollectors` (marks collectors stopped, sets the shared late-child deadline, cancels, and snapshots done channels for shutdown to wait on), and `waitForCollectors` (single shared timeout for root + children). |
| `state.go` | `State` persistence (`~/.confab/sync/{provider}/{id}.json`), process liveness checks, listing. Path builders are thin wrappers over `pkg/confabpath`; an empty provider is `provider.ErrNoProvider`. The pre-v0.16 flat layout (`~/.confab/sync/{id}.json`) is retired (kata szqt): `ListAllStates` only reads provider subdirectories, so leftover flat files are ignored, never loaded or deleted. `(*State).DeleteWithInbox` removes both the state file and the inbox file together — used by both `shutdown` and the reaper so the two-file cleanup stays consistent. |
| `stop.go` | `StopAllDaemons(timeout)` (kata 2n1f, used by `confab disable`/`uninstall`): SIGTERMs every live daemon from `ListAllStates`, polls liveness until `timeout` (`DefaultStopAllTimeout()` = `shutdownTimeout`+5s), then SIGKILLs stragglers. Returns a `StopResult` (`stopped`/`killed`/`stale`/`failed`) per state. State + inbox of killed and stale daemons are removed by `deleteStateIfOwned`, which only deletes while the on-disk state still records the same PID (a newer daemon for the same session keeps its file). |
| `reaper.go` | `ReapStaleStates()` — provider-agnostic sweep that removes state + inbox files whose PID is no longer alive. Files younger than `reapMinAge` (5s) are skipped to protect freshly-spawned daemons. Called as a goroutine from `cmd/hook_sessionstart.go` on every session-start so cleanup is opportunistic and invisible to the user (CF-549 F-up A). |

## Lifecycle

```
spawn ──> waitForTranscript (poll 2s, timeout 60s)
              │
              ▼
         save state file
              │
              ▼
         sync_disabled? ── yes ──> shutdown without final sync
              │
              ▼
         sync loop ◄──────────────────┐
           │                          │
           ├── sync_disabled? → exit  │
           ├── backendSyncEnabled?    │  (OpenCode: materialized file exists)
           ├── tryInit (lazy auth)    │
           ├── SyncAll (engine)       │
           └── sleep(interval+jitter)─┘
              │
              ▼ (SIGTERM/SIGINT / parent dead via monitorParent / 3 consecutive 404s / context cancel)
         shutdown
           ├── stop OpenCode collectors (root + children, ≤2s)
           ├── read inbox events (SessionEnd payload)
           ├── final sync (with 30s timeout)
           │     └── send session_end event (only if the final sync ran)
           └── delete inbox + state file (DeleteWithInbox)
```

## Key Types

- **`Config`** — Daemon configuration: provider, external ID, transcript path, CWD, config dir, model (Cursor), parent PID, sync interval/jitter
- **`Daemon`** — Runtime state: engine, parent-death channel, consecutive error counter
- **`State`** — Persisted to disk: external ID, paths, PIDs, start time, backend session ID

## How to Extend

**Adding daemon behavior during sync:** Hook into the sync loop in `Run()`. New behavior should go after the `tryInit()` / `engine.SyncAll()` calls. Follow the existing error handling pattern — log errors, don't crash.

**Adding a new inbox event type:** Event types are raw strings (today only `"session_end"`, written by `StopDaemonForProvider` and matched in `shutdown()`). `writeInboxEvent()` and `readInboxEvents()` take any type string and serialize/deserialize the unexported `inboxEvent` struct (`type`, `timestamp`, `hook_input` typed `*provider.SessionEndEvent`), so a new payload shape needs a new `omitempty` field. Its tags are a cross-binary wire contract (an old daemon may read a new hook's line after an auto-update), pinned by the inbox compat tests in `daemon_test.go`. Handle the new type in `shutdown()` where inbox events are processed.

**Adding new state fields:** Add to the `State` struct in `state.go`. The state is JSON-serialized, so new fields are backwards-compatible with `omitempty`.

## Invariants

- **State directory permissions are 0700.** `~/.confab/sync/` is created with restrictive permissions since state files may contain session metadata.
- **Signal channel buffer is 2** to avoid dropping signals when both SIGINT and SIGTERM arrive in quick succession.
- **Shutdown goroutine has panic recovery** to ensure state file cleanup even if shutdown logic panics.
- **State file must be deleted on exit.** If a state file exists with a dead PID, it blocks future daemon spawns until cleanup. The panic recovery handler also deletes the state file.
- **Shutdown must have a timeout** (`shutdownTimeout`, default 30s). The backend may be unresponsive, and the daemon must not hang forever.
- **Parent PID monitoring uses `signal(0)`, not `/proc`.** `os.FindProcess` + `Signal(0)` works on both macOS and Linux. `/proc` is Linux-only.
- **Daemon must be resilient to backend unavailability.** Never crash on network errors. Log the error and retry on the next sync interval.
- **Inbox file must be cleaned up on shutdown.** Stale inbox files don't cause bugs but are unnecessary clutter.
- **Shutdown triggers are exactly:** SIGTERM/SIGINT, parent death, `sync_disabled`, three consecutive 404s, and cancellation of `Run`'s context. Production passes `context.Background()`; tests stop a daemon by cancelling the context they pass to `Run`.
- **`sync_disabled` is checked only after the state file is saved** (at startup, then before every regular cycle; kata 2n1f). This is what makes `confab disable` race-free: it sets the flag before listing states, so a daemon missing from the listing saved its state later and necessarily reads the flag after it was set. When the daemon sees the flag it exits through `shutdown` with `skipFinalSync` set (cleanup, no upload). A daemon stopped by `disable`'s SIGTERM does its normal final flush. A config read error counts as enabled (`config.SyncDisabledLenient`).
- **Consecutive 404 detection.** After 3 consecutive 404 errors (`maxConsecutiveNotFound`), the daemon shuts down — the session was deleted from the backend.
- **Auth recovery.** On `ErrUnauthorized`, the daemon drops its engine to force a config re-read and a fresh engine on the next cycle. This allows users to fix their API key without restarting the daemon.
- **Codex: one daemon per root tree, not per rollout.** The hook handler walks every Codex `SessionStart` event up to its top-most root before spawning, so state files are keyed by root UUID. The running root daemon calls provider descendant discovery each sync cycle and uploads verified subagent rollouts as sidechain files. `SessionStart` events for already-running trees become no-ops.
- **OpenCode: collector materializes the data source.** OpenCode has no transcript file, so when `d.providerName == provider.NameOpencode` the daemon derives `~/.confab/opencode/<id>/messages.jsonl` (via `openCodeMaterializedPath`), points `transcriptPath` at it, and runs a `provider.OpenCodeCollector` goroutine. The collector reads OpenCode's local SQLite DB via `provider.NewDefaultOpenCodeDBReader()` (path is `CONFAB_OPENCODE_DB` → `$XDG_DATA_HOME/opencode/opencode.db` → `~/.local/share/opencode/opencode.db`) and polls at `d.syncInterval` — so the same `CONFAB_SYNC_INTERVAL_MS` knob tunes both backend sync + the SQLite poll. The path is derived **after** the no-op `waitForTranscript` (which treats the still-empty path as "OpenCode: skip the wait") and **before** the first state save, so `confab sync status` shows it (kata tfq0); the collector starts after the `sync_disabled` check, and `backendSyncEnabled()` gates `Init`/`SyncAll` on the file existing — so no empty backend session is created before the first complete message. Root-session subagents never reach here: `Opencode.ShouldSpawnForInput` refuses them at spawn time.
- **OpenCode subagent sidechain capture (CF-538, in `opencode_children.go`).** Alongside the root collector, the daemon owns a `childCollectors` pool of per-descendant `OpenCodeCollector` goroutines. `opencodeRegistrar` wraps `*sync.FileTracker`, satisfies `provider.OpencodeDescendantRegistrar`, and is injected via `engine.SetDescendantRegistrar` inside `tryInit` (rebuilt fresh after auth-failure reset). Each `SyncAll` cycle the OpenCode provider's `DiscoverDescendants` calls `RegisterOpencodeChild(childID, localPath)`; the registrar checks `engine.OpencodeChildFilesAllowed()` (the `opencode_subagents` capability flag, paired with CF-539), calls `ensureChildMaterialized`, then registers the child file (backend `file_name = opencode/<child>/messages.jsonl`, `file_type = agent`) via `FileTracker.RegisterSidechainFile` **only once `os.Stat(localPath)` succeeds** (kata azde). For a child not seen before, `ensureChildMaterialized` runs one synchronous reconcile (`provider.MaterializeOpenCodeSession`, bounded by `childPrimeTimeout`) before starting its collector goroutine, so a child with a complete message is registered and uploaded by the same `SyncAll` that discovered it (kata tfq0); the collector re-seeds from that file and re-emits nothing. A child with no complete message has no file (tracking a missing file would fail every cycle's chunk read), so it is registered on the first cycle after its file appears. Children share the daemon's `*OpenCodeDBReader` instance and the `childCollectorBase` context (a child of the daemon's main `ctx`). `shutdown()` cancels the root collector, calls `stopChildCollectors`, and waits for all `done` channels under a single 2s ceiling (`waitForCollectors`) before the final sync; a wedged collector logs Warn but cannot block shutdown indefinitely. A child the final sync discovers for the first time (created after the last regular cycle) gets **no** goroutine: `ensureChildMaterialized` reconciles it once, synchronously, so the final sync uploads it and nothing appends after the final read. All such late children share one absolute deadline, `shutdownTimeout/2` from the stop, so they cannot starve the root's final upload; one that misses it logs Warn and is captured on resume. All of `ensureChildMaterialized` runs under `childCollectorsMu`, so a child is either in the stop snapshot (and waited on) or takes the late path. Vanished children (deleted in OpenCode mid-session) keep their collectors running — the collector's 1-Warn-per-minute reconcile-error cadence surfaces the stuck state.

## Design Decisions

**Lazy authentication.** The daemon starts immediately when the provider launches a session, but the user may not have authenticated yet. `tryInit()` defers backend communication until the first sync cycle, and handles auth failures gracefully.

**Jittered sync interval.** The base interval is 30s plus 0–5s random jitter when no interval is configured (hook-spawned daemons pass an explicit interval, so their jitter comes from `CONFAB_SYNC_JITTER_MS`, default 0). This prevents thundering herd when multiple sessions start simultaneously. The jitter is applied per-cycle, not just at startup.

**State files with PID-based liveness check.** The state file stores the daemon PID. `IsDaemonRunning()` sends signal 0 to check if the process is still alive. This is more reliable than lock files (which can be orphaned) and simpler than IPC.

**Panic recovery deletes state file.** If the daemon panics, the recovery handler logs the panic and deletes the state file. This prevents a corrupt daemon from permanently blocking future spawns. A clean restart is preferred over trying to recover from unknown state.

**Inbox file for IPC.** The session-end hook (`confab hook session-end`, alias `sync stop`) passes the provider's session_end event to the running daemon via `StopDaemonForProvider(providerName, externalID, ev)`. Rather than building an IPC mechanism (socket, pipe), the stop command appends the event to an inbox JSONL file, then sends SIGTERM. The daemon reads the inbox during shutdown. This is simple and reliable.

## Testing

```bash
go test ./pkg/daemon/...
```

### Unit tests (`daemon_test.go`, `state_test.go`)
- Stop/cancel behavior, idempotency
- Inbox write/read/cleanup
- Auth recovery on 401
- State CRUD, process checks, listing

### Integration tests (`integration_test.go`)
Full lifecycle tests with mock HTTP backend. Key scenarios:
- Sync cycle (init + upload)
- Retry on backend errors
- Agent discovery (including late-appearing agents)
- Incremental sync (only new lines)
- Multiple sync cycles with appended content
- Late-appearing transcript file
- Shutdown with final sync
- Concurrent startup protection
- File truncation resilience
- Large files and chunk size limits

Override `shutdownTimeout` and `parentCheckInterval` (package vars) in tests for fast execution. Use `CONFAB_CLAUDE_DIR` / `CONFAB_CODEX_DIR` to isolate test directories per provider.

Don't sleep a fixed time and then assert what the daemon did: under CPU or fsync load the daemon's startup (state-file save, first request) can take far longer than a sync interval (kata c8bv). Wait on observed state instead, either with `waitFor(t, cond, msg)` in `integration_test.go`, which polls up to the generous `daemonWaitTimeout`, or with a channel the mock server closes. Give the daemon a cancel-only context, because a short `context.WithTimeout` can end `Run` before the work under test happens.

Shutdown's final sync only runs once the daemon has initialised with the backend, so a test that cancels must first wait for at least the init it relies on (kata kehz). For an absence check ("nothing more was uploaded", "the daemon is still running"), first `waitFor` a positive witness such as the init or the first chunk. Then a short sleep is acceptable, with a comment saying it can only weaken the check, never fail it. Bound a wait for `Run` to return with `waitExit(t, errCh, msg)` (`daemonWaitTimeout`), not a tight `time.After`. A test about the daemon exiting on its own keeps a cancel-only context, so only the daemon's own exit can satisfy it.

## Dependencies

**Uses:** `pkg/sync`, `pkg/provider`, `pkg/config`, `pkg/confabpath`, `pkg/http`, `pkg/logger`

**Used by:** `cmd/` (session-start/end hooks and their `sync start`/`stop` aliases, spawn, `sync status`, `disable`/`uninstall`, pre-tool-use state lookup)
