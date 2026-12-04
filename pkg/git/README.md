# pkg/git

Extracts git repository information from the working directory or from transcript files.

## Files

| File | Role |
|------|------|
| `git.go` | Live git commands (`DetectGitInfo`, `RemoteInfo`, `GetHeadSHA`, `GetRepoURL`, `ToGitHubURL`) and transcript extraction (`ExtractGitInfoFromTranscript`) |

## Key API

- **`DetectGitInfo(cwd)`** — Returns `*GitInfo` with repo URL, branch, commit SHA, message, author, dirty status, **configured remotes, and tracking remote** (CF-493). Returns `nil` (not error) if not in a git repo.
- **`GetHeadSHA(cwd)`** — Returns the full 40-char HEAD commit SHA. Returns empty string and nil if not in a git repo.
- **`GetRepoURL(cwd)`** — Returns `remote.origin.url`.
- **`RemoteInfo(cwd, branch)`** — Returns `(repoURL, remotes, trackingRemote)` for cwd: `remote.origin.url`, the `[]GitRemote` (merged fetch + push per remote, in `git remote -v` order), and `DetectTrackingRemote(cwd, branch)`. Checks once whether cwd is a git repo (kata w1z1); outside one, `repoURL`/`remotes` are zero, but the tracking remote is **still looked up**, so git config outside a repo (e.g. a global `branch.<b>.remote`) can supply it — kept so `git_info` stays byte-identical. `cwd == ""` returns zero values without running git. The one remote lookup behind `ExtractGitInfoFromTranscript` and pkg/sync's per-chunk `git_info`.
- **`DetectTrackingRemote(cwd, branch)`** — Returns `branch.<branch>.remote` git config value, or `""` when unset / on any error. `branch == ""` short-circuits without invoking git.
- **`DetectBranch(cwd)`** — Returns `git rev-parse --abbrev-ref HEAD` for cwd, or `""` on error. Detached HEAD returns the literal string `"HEAD"`.
- **`ToGitHubURL(gitURL)`** — Converts git remote URLs (SSH, HTTPS, `git@`) to `https://github.com/owner/repo`. Returns empty string for non-GitHub URLs.
- **`ExtractGitInfoFromTranscript(path)`** — Parses a JSONL transcript to find `gitBranch` and `cwd` fields. Used when the working directory may no longer exist. Best-effort populates remotes + tracking remote from the discovered cwd.

## How to Extend

**Adding a new git field:** Add the field to the `GitInfo` struct, then add the corresponding `git` command in `DetectGitInfo()`. Follow the existing pattern: run `gitCommand()`, check for errors, assign to struct.

## Invariants

- **All git command arguments must be hardcoded string literals or values derived from git's own output / local config.** Never pass arbitrary user input directly to `gitCommand()`. `exec.Command` doesn't invoke a shell, so injection isn't possible per se, but unvalidated args can confuse git or surface unexpected files (`--exec` style flags). Values from outside (the transcript's `gitBranch`, passed to `DetectTrackingRemote`) may only be embedded inside a fixed argument such as `branch.<b>.remote`, never passed as a standalone argument.
- **`DetectGitInfo` returns nil, not error, when not in a git repo.** Callers check for nil, not err. Being outside a git repo is normal (not an error condition).
- **`RemoteInfo` / `DetectTrackingRemote` / `DetectBranch` are silent best-effort.** Return zero values on any error (including not-a-repo); no logs even at debug level. Callers can plug them into chains without nil-checking each individually.
- **Two extraction paths exist intentionally.** Live git commands (`DetectGitInfo`) work when the repo is available. Transcript parsing (`ExtractGitInfoFromTranscript`) works when replaying sessions where the repo may be gone. Don't merge these — they serve different lifecycle phases.
- **`GitRemote` wire format mirrors CF-494's `db.GitRemote` exactly.** JSON tags are `name` / `fetch_url` / `push_url` with no `omitempty` on the URL fields — both URLs are always emitted per the locked CF-493/CF-494 wire-format decision. `parseRemoteVOutput` drops any entry with empty name or both URLs empty (CF-494 strict validation 400s the chunk otherwise).

## Testing

```bash
go test ./pkg/git/...
```

Tests create temporary git repositories with `git init` and verify extraction; tests that read git config isolate it (`isolateGitConfig`: temp `HOME`, `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_NOSYSTEM`). `ExtractGitInfoFromTranscript` tests use synthetic JSONL files. `TestRemoteLookupChecksGitRepoOnce` counts git invocations through a `PATH`-shimmed `git` wrapper (no production test seam).

## Dependencies

**Uses:** standard library (os/exec for git commands), `pkg/types` (JSONL scanner)

**Used by:** `cmd/` (post-tool-use hook for commit linking), `pkg/sync/` (metadata extraction)
