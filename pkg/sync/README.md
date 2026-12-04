# pkg/sync

Sync engine that orchestrates incremental transcript uploads to the backend. Handles file tracking, chunking, agent discovery, and chunk upload. Provider-specific behavior (metadata extraction, descendant discovery, root metadata attachment) lives entirely in `pkg/provider`; the engine dispatches through the `provider.Provider` interface (see CF-397).

The engine is fully **file-based** and provider-agnostic about its source: it reads whatever local file the daemon points `transcriptPath` at. For Claude/Codex/Cursor that is the tool's own JSONL; for OpenCode the daemon **materializes** the session from OpenCode's local SQLite DB into `~/.confab/opencode/<id>/messages.jsonl` and points `transcriptPath` there, so the materialized file is tracked, redacted (`ReadChunk`), chunked, and uploaded exactly like any transcript — no OpenCode-specific code in this package. Because `TrackedFile` separates local `Path` from backend `Name`, the backend `file_name` is just the base (`messages.jsonl`).

## Files

| File | Role |
|------|------|
| `engine.go` | `Engine` — orchestrates init, sync loop, agent discovery (BFS); dispatches provider behavior via `InitTranscript`/`DiscoverDescendants`/`DiscoverWorkflowFiles`/`AnnotateChunk`. Owns capability gating (`resolveCaps`, `workflowFileTypeAllowed`, `OpencodeChildFilesAllowed`). `UnmatchedBackendFiles()` lists backend-known files no discovery found locally; `SyncAll` warns once per newly unmatched name (`warnedUnmatched`, kata 38mv), and the daemon's shutdown log and `confab save` report them. Exposes `Tracker()` and `SetDescendantRegistrar()` (CF-538) so the daemon can wrap the tracker for OpenCode child-collector spawn. Includes the `chunkView` adapter that satisfies `provider.ChunkView` |
| `client.go` | `Client` (`NewClient(cfg)`, or `WrapClient(httpClient)` to reuse an existing `pkg/http` client, as `confab list` does) — HTTP API methods for init, chunk upload, events, summary updates, GitHub linking, and the `Capabilities()` probe (`GET /api/v1/capabilities`). Defines the `Capabilities` struct (`workflow_files`, `workflow_journal`, `opencode_subagents`, `session_list` — the last read by `confab list`, not the engine) and the `ChunkMetadata` wire struct (`git_info`, `summary`, `first_user_message`, `codex_rollout`, plus Cursor's `latest_message_at` (`*time.Time`, RFC3339) and `model` (spm9)); `codex_rollout` is a `*provider.CodexRolloutMetadata` |
| `tracker.go` | `FileTracker` — tracks file state, reads chunks with byte-offset seeking, discovers agent files (Claude transitive discovery). `InitFromBackendState` records each backend file's position in `backendPositions` and creates only the root transcript entry; every registration (`trackAgentFile`, `RegisterSidechainFile`, `RegisterCodexRollout`) builds its entry through `newTracked`, which seeds `LastSyncedLine` from that map. `UnmatchedBackendFiles` lists backend names not tracked locally (kata 38mv). Implements `provider.TranscriptRegistrar` (via `*TrackedFile.SetCodexRollout`), `provider.DescendantRegistrar` (via `*FileTracker.RegisterCodexRollout`, which tracks each Codex descendant rollout as an `agent` sidechain carrying its `CodexRollout` metadata; idempotent, first metadata wins; the root rollout's metadata goes on the transcript entry via `SetCodexRollout` instead), `provider.WorkflowRegistrar` (via `SubagentsDir` + `RegisterSidechainFile`), and `provider.RootTranscriptProvider` (via `RootTranscriptPath`). `RegisterSidechainFile` (renamed from CF-533's `RegisterWorkflowFile` to generalize across CF-533 workflow files + CF-538 OpenCode children) registers a path-encoded backend `file_name` with a local disk `Path`; idempotent overwrite preserves sync position. `RootTranscriptPath` exposes the root transcript path so providers whose subagent layout differs from Claude's (Cursor — kata 2brd) derive their subagents dir from it rather than from `SubagentsDir` |
| `summary_link.go` | Links child session summaries to parent sessions via `leafUuid` |

## Three Components

### Engine (orchestrator)
`Engine.Init()` registers the session with the backend, receiving the current sync state (last synced line per file), then calls `provider.InitTranscript(transcript, ...)` so the provider can attach root-level metadata (Codex attaches `codex_rollout`; Claude is a no-op). `Engine.SyncAll()` performs a BFS traversal: it first calls `provider.DiscoverDescendants(tracker, externalID)` once per cycle (Codex walks the SQLite subtree; Claude is a no-op) and `provider.DiscoverWorkflowFiles(tracker, allow)` (Claude scans `subagents/workflows/`; Codex is a no-op), then for each tracked file checks for changes, reads a chunk, dispatches `provider.AnnotateChunk(chunkView, sentFirst, redact)`, uploads, and discovers new agent files via `tracker.DiscoverNewFiles` (Claude's transitive content-driven discovery). Codex descendants are registered as `file_type=agent` sidechain files under the root's backend session.

### Workflow subagent files + capability gating (CF-533)

Claude's `Workflow` tool spawns subagents whose transcripts live at
`<session>/subagents/workflows/<runId>/agent-<id>.jsonl`, plus a per-run
`journal.jsonl`. These carry no `agentId` in the main transcript, so the
Claude provider discovers them by **scanning that directory** (not via
`ExtractAgentIDsFromMessage`) in `provider.DiscoverWorkflowFiles`, and registers
them through `FileTracker.RegisterSidechainFile` with **path-encoded** backend
`file_name`s (forward slashes, written verbatim — the backend resolves
`<runId>` from the path and `<id>` via `path.Base`):

- `subagents/workflows/<runId>/agent-<id>.jsonl` → `file_type=agent`
- `subagents/workflows/<runId>/journal.jsonl` → `file_type=workflow_journal`

`agent-<id>.meta.json`, `wf_<runId>.json`, and the script file are **not**
uploaded. Once registered, workflow files flow through the ordinary
`ReadChunk`→`UploadChunk` path: incremental byte-offset/line tracking,
idempotent re-sync, and **redaction applies to every line** (including the
journal's free-text `result`).

**Capability gate.** Because the CLI may be newer than a self-hosted backend,
uploads are gated on the backend advertising support. The engine probes
`GET /api/v1/capabilities` (body **is** a flat object of boolean flags —
`workflow_files`, `workflow_journal`, `opencode_subagents`, `session_list` —
no wrapper; absent keys decode as false) **lazily** — only when the provider actually finds a workflow run
dir, so non-workflow sessions never probe. `resolveCaps` caches only
**definitive** answers: a `404` (old backend → every flag false) or a clean `200`
(parsed flags). A transient failure (network / timeout / 5xx / malformed body)
is **not** cached, so the next cycle re-probes. `workflowFileTypeAllowed`
gates **per flag**: `agent` files require `workflow_files`, the journal
requires `workflow_journal` — a backend reporting only one uploads only that
kind. Once the backend has definitively reported support for neither, the
engine short-circuits the provider call so the directory is no longer scanned.

#### `journal.jsonl` line schema (the CF-534/535 read contract)

The CLI uploads `journal.jsonl` **verbatim and never parses it**; the schema
below is what is observed on disk and is owned by the Claude **Workflow
harness**, so it **may evolve** — consumers (CF-534 Workflows card, CF-535
Agents-card rows) must tolerate unknown and missing fields. Each line is one
JSON object:

```jsonc
// agent lifecycle markers, keyed by a content-addressed dedup key:
{"type": "started", "key": "v2:<hash>", "agentId": "<id>"}
{"type": "result",  "key": "v2:<hash>", "agentId": "<id>", "result": <string|object>}
```

Fields: `type` (`"started"` | `"result"`), `key` (dedup key), `agentId`
(matches the run dir's `agent-<id>.jsonl`), and `result` (present only on
`result` lines; an arbitrary JSON string or object — the subagent's return
value). Observed line types are `started`/`result`; treat the set as open.

### Client (API)
Thin wrapper around `pkg/http.Client` that marshals/unmarshals request types for the sync API endpoints: `/api/v1/sync/init`, `/api/v1/sync/chunk`, `/api/v1/sync/event`, `/api/v1/capabilities`, and session-specific endpoints for summaries and GitHub links.

### FileTracker (file I/O + state)
Manages the mapping between files on disk and their sync state. `ReadChunk()` seeks to the last known byte offset, reads new **complete** (newline-terminated) lines up to the chunk size limit, applies redaction, and extracts agent IDs. It also returns the file's stat, taken on the open handle before scanning; when it finds no new lines the engine records that stat with `MarkUnchanged()`, so `HasFileChanged()` stays false until the file changes (kata m5zd). `DiscoverNewFiles()` finds new agent files both from collected agent IDs and by scanning the subagents directory.

Per-chunk `git_info` extraction (CF-493) is provider-agnostic with two paths in `ReadChunk`, each guarded by the `gitInfo == nil` first-wins check:
- `gitInfoFromClaudeMessage` — Claude transcript messages carry inline `gitBranch` + `cwd`; populates `Branch` from the message and `RepoURL`, `Remotes`, `TrackingRemote` via `git.RemoteInfo(cwd, branch)`. Always non-nil once `gitBranch` is set: an absent or non-repo cwd gives branch-only info.
- `gitInfoFromCodexSessionMeta` — Codex rollouts (both root transcripts and descendant agent files) begin with a `session_meta` line whose payload carries `cwd`; runs `git.DetectBranch(cwd)` + `git.RemoteInfo(cwd, branch)` and populates all four CF-494-resolver-required fields. Returns nil (no `git_info`) when cwd has no remotes.

## Data Flow

```
SyncAll() loop:
  HasFileChanged? ──no──> skip
       │yes
       ▼
  ReadChunk(maxBytes)
    ├── stat the open file (before scanning)
    ├── seek to ByteOffset
    ├── read complete lines until maxBytes (hold back an unterminated tail)
    ├── extract agent IDs + git_info (pre-redaction)
    ├── apply redaction
    └── return Chunk + stat
       │
       ├── chunk == nil ──> MarkUnchanged (record stat) → next file
       ▼
  provider.AnnotateChunk (summary / first_user_message / codex_rollout /
    latest_message_at, from the redacted lines) + stamp model
       │
       ▼
  UploadChunk (redacted lines + redacted metadata)
       │
       ▼
  UpdateAfterSync (update byte offset + line count)
       │
       ▼
  DiscoverNewFiles (from collected agent IDs + directory scan)
       │
       ▼
  Add new files to queue → repeat
```

## How to Extend

**Adding a new API endpoint:** Add request/response types in `client.go`, add a method on `Client`, call it from the engine or command layer.

**Adding new metadata extraction:** Modify the appropriate provider's `AnnotateChunk` in `pkg/provider/{claude,codex,opencode,cursor}.go`. Metadata is extracted from the chunk's lines, which `ReadChunk` has already redacted; the extracted values then go through the `redact` closure passed to `AnnotateChunk` before being attached to the chunk via the `ChunkView` setters.

**Tracking a new file type:** Add discovery logic in `DiscoverNewFiles()` (for content-driven discovery), the provider's `DiscoverDescendants` (for external-state discovery), or `DiscoverWorkflowFiles` (for directory-scanned, capability-gated workflow files). Set the file type in `TrackedFile.Type`. The rest of the pipeline (read, chunk, upload) is file-type agnostic.

**Gating behavior on backend support:** Add a field to the `Capabilities` struct (`client.go`), have the backend advertise it via `GET /api/v1/capabilities`, and gate in the engine. Default any absent field to `false` (older backends omit the endpoint → `404`); cache only definitive answers and re-probe on transient failures. Copy the JSON key verbatim from confab-web `backend/internal/api/capabilities.go` and add it to the backend body in `TestCapabilities_DecodesBackendContractBody` — fakes that use the CLI's own key can't catch a mismatch (kata c38p: `opencode_subagents` was read as `opencode_subagent_files`, so OpenCode subagents never uploaded).

**Adding a new provider:** Implement `provider.Provider` (including the sync-loop methods `InitTranscript`, `DiscoverDescendants`, `DiscoverWorkflowFiles`, `AnnotateChunk`) and register it in `pkg/provider/provider.go`'s registry. Zero changes required in `pkg/sync/engine.go` — the engine dispatches everything through the interface.

**Driving per-discovery side effects from the daemon (OpenCode pattern, CF-538):** When a provider's `DiscoverDescendants` needs to spawn goroutines or check capabilities (things the engine and `FileTracker` know nothing about), the daemon wraps the engine's `FileTracker` in a provider-specific registrar (implementing an extension of `provider.DescendantRegistrar`) and injects it via `Engine.SetDescendantRegistrar`. The provider type-asserts to the extension inside `DiscoverDescendants`; a missed assertion logs Warn and degrades gracefully. The engine remains provider-agnostic — the extension lives entirely in the daemon and provider packages.

## Invariants

- **Chunks must not exceed 14MB** (`DefaultMaxChunkBytes`). The backend rejects larger payloads. The limit is 14MB not 16MB to leave headroom for JSON encoding overhead.
- **`Init()` must be called before `SyncAll()`.** The engine needs a backend session ID and initial sync state. `IsInitialized()` is exactly "has a backend session ID"; an init response with an empty `session_id` is an `Init` error, so the daemon retries rather than syncing to nowhere.
- **After upload failure, state must be refreshed from backend** (`refreshStateFromBackend`). This handles the case where the server received and stored data but the client timed out before receiving the response. Without refresh, the client would re-upload duplicate lines. `FileTracker.InitFromBackendState` is the shared path for initial and refreshed backend file state. A refresh updates tracked entries **in place** (`LastSyncedLine` = backend, `ByteOffset` = 0; `Path`/`Type`/`CodexRollout` and the `*TrackedFile` pointer are kept), so a refresh mid-`SyncAll` doesn't orphan the pointers the BFS loop still holds.
- **Agent discovery uses BFS with cycle detection.** The `knownAgentIDs` set prevents infinite loops when agents reference each other. Max 10 BFS iterations as a safety bound.
- **Redaction must happen in `ReadChunk()` before lines leave the tracker.** Never upload unredacted content. The same call site covers Claude transcripts, Claude agent files, and Codex rollouts; `redactor.RedactJSONLine` is JSON-shape-agnostic, so no per-provider branching is needed.
- **Provider metadata is extracted from already-redacted lines, then redacted again.** `AnnotateChunk` reads the chunk's lines (redacted in `ReadChunk`) and passes summary / first-user-message through the `redact` closure. Only agent IDs and `git_info` are taken from raw lines, inside `ReadChunk`.
- **Byte offsets must be maintained accurately.** `ReadChunk` returns `NewOffset` which is the exact byte position after the last line read, counted from the bytes consumed (including `\n` or `\r\n`). `UpdateAfterSync` stores this for the next read. Incorrect offsets cause duplicate or missing lines.
- **Only complete lines are uploaded (kata m5zd).** `ReadChunk` reads only newline-terminated lines; an unterminated final line (a write in progress, or a crash-truncated line) is neither counted nor uploaded, including on the final sync and `confab save`. Offsets advance only over complete lines and only via `UpdateAfterSync`.
- **A no-new-lines read records the pre-scan stat via `MarkUnchanged`.** It sets only `LastModTime`/`LastSize`, never `LastSyncedLine`/`ByteOffset`, so a file shorter than the backend's position keeps re-counting from the start when it next changes. The stat must be taken before the scan: one taken after could record growth that was never read.
- **Init never invents local paths; discovery is the sole path authority (kata 38mv).** The backend stores only `file_name` + `last_synced_line`, so `InitFromBackendState` records positions and creates no entry for any non-transcript file. A file is tracked only once its provider's discovery finds it on disk (Claude `agent-*` via the `DiscoverNewFiles` dir scan; workflow, Cursor, OpenCode and Codex at the top of `SyncAll`), and registration seeds its position from the backend's — the backend rejects any chunk whose `first_line` isn't `last_synced_line + 1`, so a rediscovered file must never restart at line 0. A backend file no discovery finds (deleted, moved, Codex state DB missing, capability probe still pending) is listed by `UnmatchedBackendFiles` and skipped without an error; it syncs again once discovery finds it. Guessing a Claude-layout path here is what broke Codex children after a restart (GitHub #102).
- **Directory scan in `DiscoverNewFiles` catches agents from already-synced lines.** After a daemon restart, agent IDs from previously-synced lines are lost from memory. The directory scan recovers them.
- **`codex_rollout` metadata rides on first chunks only.** `provider.Codex.AnnotateChunk` attaches `ChunkMetadata.CodexRollout` whenever `c.FirstLine() == 1` and the tracked file carries a `CodexRollout`. On retry after a failed upload, `FirstLine` remains 1 so the metadata is automatically resent — the backend upsert is idempotent. `refreshStateFromBackend` updates tracked entries in place, so `TrackedFile.CodexRollout` survives and retries don't lose the payload.
- **Cursor session metadata (spm9).** Cursor's transcript lines carry no per-line timestamp, so the backend opts Cursor out of timestamp extraction and feeds `session.last_message_at` solely from `ChunkMetadata.LatestMessageAt`, which `provider.Cursor.AnnotateChunk` sets from the transcript file mtime on transcript chunks. The session's `model` (Cursor's only model signal, sourced from the `sessionStart` hook) is session-constant, so it is plumbed via `EngineConfig.Model` → `Engine.model` and stamped onto transcript chunks engine-side (generic + `omitempty`: providers whose model is empty send nothing, so no provider branch lives in the engine). The backend persists `model` from Cursor transcript chunks into its `cursor_session_meta` sidecar (first non-empty value wins; confab-web zsr6).
- **The engine has no provider-name branches.** `TestEngine_NoProviderNameLiterals` in `engine_dispatch_test.go` scans `engine.go` for `NameCodex` / `NameClaudeCode` literals and fails CI if either appears. New provider-specific behavior must live in `pkg/provider`, not the engine.
- **Workflow uploads are capability-gated, and gating is per-flag.** Never send `workflow_journal` files or path-encoded agent names to a backend that didn't advertise the matching flag — an older backend would silently mis-store them. The `allow` predicate is the single gate; the provider classifies, the engine decides.
- **Backend capability is assumed stable for a backend.** CF-532 ships both flags permanently, so the engine caches a definitive answer for its lifetime and does not handle a mid-life downgrade (a daemon restart re-probes a fresh engine). Only transient probe failures re-probe within a session.
- **Workflow `file_name`s are path-encoded with forward slashes and written verbatim.** `subagents/workflows/<runId>/...` is load-bearing: the backend parses `<runId>` from the path and `<id>` via `path.Base`. Never flatten them. Redaction still applies to every workflow line, including the journal.

## Design Decisions

**BFS for agent discovery.** Agents can spawn sub-agents transitively (A references B, B references C). BFS ensures all transitive agents are discovered and synced, not just direct children. The iteration cap (10) prevents runaway discovery.

**Byte-offset seeking instead of re-reading.** For large transcripts (megabytes), seeking to the last read position is far more efficient than re-reading from the start and skipping lines.

**`refreshStateFromBackend` after upload failure.** When a chunk upload times out, the server may have stored the data. Without refreshing, the next `SyncAll()` would re-upload the same lines. The refresh call gets the server's actual `LastSyncedLine` and updates the tracked entries in place. Auth errors during refresh are propagated (can't recover without re-auth).

**Summary link injection.** When a transcript contains a summary with a `leafUuid`, it means this session is a continuation of a previous one. `linkSummaryToPreviousSession` finds the parent transcript by scanning other JSONL files for the matching UUID, then calls the backend to update the parent's summary. This is best-effort — failures are logged but don't block sync.

## Testing

```bash
go test ./pkg/sync/...
```

- **`NewWithBackend()`** takes the backend and redactor directly; `New` builds both from an `UploadConfig` and delegates to it
- **`backendtest.SyncBackend`** is the mock sync API shared with `pkg/daemon` tests; `engine_test.go` wraps it in `mockBackend` to decode the recorded bodies into this package's request types
- **`engine_test.go` / `tracker_test.go`** — unit tests for incremental sync, agent discovery, byte offsets, chunking
- **`tracker_gitinfo_test.go`** — table tests pinning the exact per-chunk `git_info` JSON for Claude transcript lines and Codex `session_meta` lines (absent / missing / non-repo / no-remote / full repo cwds) against real temp repos, with git config isolated from the developer's own
- **`integration_test.go`** — full engine lifecycle with mock HTTP backend: init, multi-cycle sync, agent discovery, error recovery, large files, chunk size limits

## Dependencies

**Uses:** `pkg/config`, `pkg/git`, `pkg/http`, `pkg/logger`, `pkg/provider`, `pkg/redactor`, `pkg/types`

**Used by:** `pkg/daemon/` (sync loop), `cmd/` (save command, post-tool-use linking, `confab list` capability probe)
