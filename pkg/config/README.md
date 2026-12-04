# pkg/config

Configuration management for Confabulous Code's own config (`~/.confab/config.json` and its backend bindings) and bundled skill file content.

Hook install/uninstall logic, including the Claude `settings.json` read/atomic-update plumbing, lives in `pkg/hookconfig`. This package owns Confabulous Code's config, the shared file helpers (`ReadFileIfExists`, `WriteFileAtomic`), the tool-name constants, and the bundled skill templates installed by provider clients.

## Files

| File | Role |
|------|------|
| `config.go` | `GetBinaryPath` and the tool-name constants (`ToolNameBash`, `ToolNameMCPGitHubCreatePR`, `ToolNameCursorShell`) shared by the `cmd/` tool-use hooks and `pkg/hookconfig`'s matchers. |
| `upload.go` | Confabulous Code config: read/write `~/.confab/config.json`, validation, default redaction patterns, `ParseLogLevel`. `UploadConfig.Bindings` (`provider → canonical config dir → {backend_url, api_key}`, omitempty) holds per-config-dir backends; only creds vary per binding, redaction/log-level/auto-update stay global. `GetUploadConfig` is documented default/global only. `SyncDisabled` (`sync_disabled`, omitempty, global; kata 2n1f) is set by `confab disable`/`uninstall` and cleared by `enable`/`setup`: `IsSyncDisabled` (returns read errors), `SyncDisabledLenient` (error → enabled, for hooks and the daemon), `SetSyncDisabled` (reports whether it changed; writes nothing when it did not). `SaveUploadConfig` writes through `WriteFileAtomic` (temp file + rename) because every hook reads the file concurrently. `ReadFileIfExists(path)` returns `(data, exists, err)`: a missing file is `exists=false` with no error, any other read failure is an error (one read, no stat-then-read race); `GetUploadConfig` and `pkg/hookconfig`'s Claude, Codex and Cursor readers use it. |
| `binding.go` | Per-(provider, config dir) backend bindings (kata hpec): `Binding`, `BindingCreds`, `ResolveBinding(provider, dir, defaultDir)` (canonicalizes via `pkg/pathcanon`; collapses to the default binding when dir == defaultDir), `GetUploadConfigFor` (merges global fields + binding creds; returns `ErrNoBinding` for an unbound custom dir — callers must NOT fall back to default), `SetBindingCredentials`, `EnsureAuthenticatedFor` (the only auth gate since `EnsureAuthenticated` was removed, kata r50m: keeps `ErrNoBinding`, wraps read errors as "failed to get config", and says "Run 'confab login' first" for the default binding or "Run 'confab setup' for this config dir first" for a custom one), `BoundDirs(provider)` (the sorted canonical binding keys; used by Claude's transcript-path guard, by `confab uninstall`, and as the hooks' no-bindings short-circuit). |
| `paths.go` | `CONFAB_DISABLE_LINK_FROM_GITHUB` (`IsLinkFromGitHubDisabled`). `~/.confab` paths use `pkg/confabpath`; `~/.claude` (and `CONFAB_CLAUDE_DIR`) belongs to `pkg/provider`. |
| `bundled_skills.go` | Bundled-skill registry (`bundledSkills`: one ordered slice of name + stub + payload template; `BundledSkillNames` derives from it), `skillTarget` (what both render for: `Provider`, plus `ConfigDir` for claude-code and, for payloads, the canonical `StateDir`; `Flags()` renders `--provider <p>` and the single-quoted `--config-dir '<dir>'`; `ShellSingleQuote(s)` (POSIX single-quoting, also used by cmd's Cursor link injection); `RawGlob()` is the local raw-transcript glob under `StateDir` for claude-code/codex and empty for cursor/opencode), the `SkillProvider*` name constants (a copy of `provider.Name*`, since this package cannot import `pkg/provider`; `pkg/provider`'s `TestSkillProviderConstantsMatchProviderNames` keeps them equal), `BundledSkillPayload(provider, configDir, stateDir, name)` (the instructions `confab skills show` prints; `stateDir` is required), and `InstallBundledSkills` / `UninstallBundledSkills` / `IsBundledSkillInstalled` for provider-local `skills/<name>/SKILL.md` layouts |
| `skill_retro.go` | `/retro` stub and payload `text/template`s, rendered per provider and config dir |

## Config and Skills

### Confabulous Code config (`~/.confab/config.json`)
Managed by `upload.go`. Contains backend URL, API key, log level, auto-update flag, redaction settings, the global `sync_disabled` flag, and per-config-dir `bindings`. This is Confabulous Code's own config — we control the schema entirely. (Claude Code's `settings.json`, which Claude Code owns, is read and updated by `pkg/hookconfig`.)

### Bundled provider skills
Managed by `bundled_skills.go` and `skill_retro.go` (and future `skill_*.go` files). Skills are standalone `SKILL.md` files installed by provider clients into their local skill layouts: Claude uses `~/.claude/skills/<name>/SKILL.md`; Codex uses `~/.codex/skills/<name>/SKILL.md`; OpenCode uses `~/.config/opencode/skills/<name>/SKILL.md`; Cursor uses `~/.cursor/skills/<name>/SKILL.md`.

Skills use **lazy disclosure** (kata 9298). The installed `SKILL.md` is a short **stub**: frontmatter plus "run `confab skills show <name> --provider <p>` and follow what it prints". The full instructions (the **payload**) come from `BundledSkillPayload`, so they update with the binary rather than with the installed file. Install writes nothing when the file already holds the current stub; a file that differs is backed up to `SKILL.md.bak` (replacing any earlier backup) and then overwritten. If the backup write fails, the install aborts rather than silently overwrite.

**Per-config-dir routing (kata jpdh).** A claude-code install bakes its own dir into the stub as `--config-dir '<dir>'` (canonicalized with `pathcanon.CanonicalDir`, the binding key, and single-quoted with `ShellSingleQuote`), so `/retro` run from a custom-dir Claude reaches that dir's bound backend. `confab skills show --config-dir` passes the dir into the payload, whose `confab retro` and `confab session download` commands carry the same `--provider`/`--config-dir`. The default dir is baked too; `ResolveBinding` maps it to the default binding. Codex, OpenCode and Cursor stubs carry `--provider` only. Because the stub depends on the install dir, a stub rendered for another dir (or an older stub without `--config-dir`) counts as different and is rewritten.

## Key Types

- **`UploadConfig`** — Confabulous Code's configuration (backend URL, API key, redaction settings)
- **`ParseLogLevel(string)`** — translates a config `log_level` value to `logger.Level`. Called from `cmd/root.go` (`applyLogLevel`) at process startup.
- **`RedactionConfig`** — Redaction enabled flag, use_default_patterns, custom pattern list
- **`RedactionPattern`** — Individual redaction pattern (name, regex, type, capture group, field pattern); `pkg/redactor` compiles it directly

## How to Extend

### Adding a new Confabulous Code config field
1. Add the field to `UploadConfig` in `upload.go`
2. Add validation in `(*UploadConfig).Validate()` (called by `SaveUploadConfig()`) if needed
3. Update the setup flow in `cmd/setup.go` to prompt for / set the field

### Adding a new hook type
Hook install/uninstall lives in `pkg/hookconfig` — see that package's README. The wiring into `cmd/` flows through `pkg/provider`'s `Provider` interface: `cmd/hooks.go` and `cmd/setup.go` call `p.InstallHooks()`, which delegates to `hookconfig` per provider.

### Adding a new bundled skill
1. Add a stub and a payload `text/template` in `skill_<name>.go`. Both execute against `skillTarget`; the stub must tell the agent to run `confab skills show <name> {{.Flags}}` and allow it in `allowed-tools`; every confab command in the payload that reads a backend must carry `{{.Flags}}` too. Provider differences live in the payload as template conditionals (`/retro` uses `.RawGlob` for the local raw-transcript lookup, rooted at the provider's state dir, and `.IsCodex` for the rollout wording; OpenCode and Cursor have no glob and go straight to `confab session download`, kata jvwq).
2. Add the skill to `bundledSkills` in `bundled_skills.go` (its position is its install order).
3. Keep path/layout decisions in `pkg/provider`; `pkg/config` only receives a state directory and provider name.
4. Add/update tests for Claude, Codex, and OpenCode installs so all provider paths stay covered.

## Invariants

- **A missing file is not an unreadable one.** Readers that treat "no file" as defaults use `ReadFileIfExists`, which reports only `fs.ErrNotExist` as missing; every other read error is returned, so a caller never overwrites a file it could not read.
- **Config file permissions:** `0600` for `~/.confab/config.json` (contains API key).
- **Directory permissions:** `0700` for `~/.confab/` created by Confabulous Code. Restrictive permissions prevent other users on shared systems from reading config or API keys.
- **`GetDefaultRedactionPatterns()` order matters among value-based patterns.** More specific value patterns (e.g., `sk-ant-api03-...`) must come before general ones to avoid partial matches. Field-based patterns run in their own first pass, so their position does not matter.

## Design Decisions

**Bundled skills are a stub plus a binary-printed payload.** The installed file only points at `confab skills show`, so instruction changes ship with the binary and reach every provider without rewriting user files. Stub and payload render per provider from one `skillTarget`, since harnesses differ in local transcript layout. `InstallBundledSkills` installs the current bundle and touches nothing else in the skills dir.


## Testing

```bash
go test ./pkg/config/...
```

Tests cover config validation, bindings, `ReadFileIfExists`, and bundled skill install/uninstall behavior. Claude settings.json and hook install/uninstall tests live in `pkg/hookconfig`.

## Dependencies

**Uses:** `pkg/confabpath` (`~/.confab` path-builder for `getConfigPath`), `pkg/pathcanon` (binding keys, the dir baked into skill stubs), `pkg/logger`. This package cannot import `pkg/provider` (`pkg/provider` imports `pkg/hookconfig`, which imports `pkg/config`), which is why the `SkillProvider*` names are copies.

**Used by:** `cmd/` (setup, login, hooks, status), `pkg/daemon/` (binding auth, `sync_disabled`), `pkg/hookconfig/` (`ReadFileIfExists`, `WriteFileAtomic`, `GetBinaryPath`, tool-name constants), `pkg/http/` (upload config), `pkg/provider/` (bindings, skills install), `pkg/redactor/` (redaction patterns), `pkg/sync/` (upload config)
