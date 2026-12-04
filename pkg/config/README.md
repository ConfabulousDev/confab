# pkg/config

Configuration management for Confabulous Code's own config, Claude Code's settings file, and bundled skill file content.

Hook install/uninstall logic lives in `pkg/hookconfig`. This package owns the generic plumbing — atomic settings updates, settings struct, paths — and the bundled skill templates installed by provider clients.

## Files

| File | Role |
|------|------|
| `config.go` | `ClaudeSettings` struct + `AtomicUpdateSettings`/`AtomicUpdateSettingsAt` and `ReadSettings`/`ReadSettingsAt` (read/modify/write a settings.json with mtime-based optimistic locking). The zero-arg forms target the default (env-resolved) path; the `*At(settingsPath, …)` forms take an explicit path so hooks can install into a non-default config dir (kata hpec — `ClaudeCode.InstallHooks` passes `p.SettingsPath()`). Generic accessor helpers: `GetHooksMap`, `GetEventHooks`, `SetEventHooks`. Tool-name constants used by `pkg/hookconfig`. |
| `upload.go` | Confabulous Code config: read/write `~/.confab/config.json`, validation, default redaction patterns, `ParseLogLevel`. `UploadConfig.Bindings` (`provider → canonical config dir → {backend_url, api_key}`, omitempty) holds per-config-dir backends; only creds vary per binding, redaction/log-level/auto-update stay global. `GetUploadConfig` is documented default/global only. `SyncDisabled` (`sync_disabled`, omitempty, global; kata 2n1f) is set by `confab disable`/`uninstall` and cleared by `enable`/`setup`: `IsSyncDisabled` (returns read errors), `SyncDisabledLenient` (error → enabled, for hooks and the daemon), `SetSyncDisabled` (reports whether it changed; writes nothing when it did not). `SaveUploadConfig` writes through `WriteFileAtomic` (temp file + rename) because every hook reads the file concurrently. |
| `binding.go` | Per-(provider, config dir) backend bindings (kata hpec): `Binding`, `BindingCreds`, `ResolveBinding(provider, dir, defaultDir)` (canonicalizes via `pkg/pathcanon`; collapses to the default binding when dir == defaultDir), `GetUploadConfigFor` (merges global fields + binding creds; returns `ErrNoBinding` for an unbound custom dir — callers must NOT fall back to default), `SetBindingCredentials`, `EnsureAuthenticatedFor` (the only auth gate since `EnsureAuthenticated` was removed, kata r50m: keeps `ErrNoBinding`, wraps read errors as "failed to get config", and says "Run 'confab login' first" for the default binding or "Run 'confab setup' for this config dir first" for a custom one), `HasBindings`, `BoundDirs(provider)` (the sorted canonical binding keys; used by Claude's transcript-path guard and by `confab uninstall`). |
| `paths.go` | Claude state-dir resolution (`~/.claude`) with `CONFAB_CLAUDE_DIR` override. `~/.confab` paths use `pkg/confabpath`. |
| `bundled_skills.go` | Bundled-skill registry (`bundledSkills`: name → stub + payload template), `skillTarget` (what both render for: `Provider`, plus `ConfigDir` for claude-code and, for payloads, the canonical `StateDir`; `Flags()` renders `--provider <p>` and the single-quoted `--config-dir '<dir>'`; `RawGlob()` is the local raw-transcript glob under `StateDir` for claude-code/codex and empty for cursor/opencode), the `SkillProvider*` name constants (a copy of `provider.Name*`, since this package cannot import `pkg/provider`; `pkg/provider`'s `TestSkillProviderConstantsMatchProviderNames` keeps them equal), `BundledSkillPayload(provider, configDir, stateDir, name)` (the instructions `confab skills show` prints; `stateDir` is required), and install/uninstall/check plus `InstallBundledSkills` helpers for provider-local `skills/<name>/SKILL.md` layouts |
| `skill_retro.go` | `/retro` stub and payload `text/template`s, rendered per provider and config dir |

## Two Config Systems

### Confabulous Code config (`~/.confab/config.json`)
Managed by `upload.go`. Contains backend URL, API key, log level, auto-update flag, and redaction settings. This is Confabulous Code's own config — we control the schema entirely.

### Claude Code settings (`~/.claude/settings.json`)
Managed by `config.go`. Contains hooks that Claude Code reads to fire events. We install/uninstall hooks here, but Claude Code owns the file and other tools may write to it concurrently.

### Bundled provider skills
Managed by `bundled_skills.go` and `skill_retro.go` (and future `skill_*.go` files). Skills are standalone `SKILL.md` files installed by provider clients into their local skill layouts: Claude uses `~/.claude/skills/<name>/SKILL.md`; Codex uses `~/.codex/skills/<name>/SKILL.md`; OpenCode uses `~/.config/opencode/skills/<name>/SKILL.md`; Cursor uses `~/.cursor/skills/<name>/SKILL.md`.

Skills use **lazy disclosure** (kata 9298). The installed `SKILL.md` is a short **stub**: frontmatter plus "run `confab skills show <name> --provider <p>` and follow what it prints". The full instructions (the **payload**) come from `BundledSkillPayload`, so they update with the binary rather than with the installed file. Install writes nothing when the file already holds the current stub; a file that differs is backed up to `SKILL.md.bak` (replacing any earlier backup) and then overwritten. If the backup write fails, the install aborts rather than silently overwrite.

**Per-config-dir routing (kata jpdh).** A claude-code install bakes its own dir into the stub as `--config-dir '<dir>'` (canonicalized with `pathcanon.CanonicalDir`, the binding key, and single-quoted with `utils.ShellSingleQuote`), so `/retro` run from a custom-dir Claude reaches that dir's bound backend. `confab skills show --config-dir` passes the dir into the payload, whose `confab retro` and `confab session download` commands carry the same `--provider`/`--config-dir`. The default dir is baked too; `ResolveBinding` maps it to the default binding. Codex, OpenCode and Cursor stubs carry `--provider` only. Because the stub depends on the install dir, a stub rendered for another dir (or an older stub without `--config-dir`) counts as different and is rewritten.

## Key Types

- **`UploadConfig`** — Confabulous Code's configuration (backend URL, API key, redaction settings)
- **`ParseLogLevel(string)`** — translates a config `log_level` value to `logger.Level`. Called from `pkg/loginit` at process startup.
- **`ClaudeSettings`** — Wrapper around `map[string]any` for Claude Code settings, preserving unknown fields
- **`ErrHooksTypeMismatch`** — Exported sentinel error returned when the `"hooks"` field in `settings.json` exists but is not a JSON object. Callers can check `errors.Is(err, ErrHooksTypeMismatch)` and surface a clear message asking users to fix the file manually.
- **`RedactionConfig`** — Redaction enabled flag, use_default_patterns, custom pattern list
- **`RedactionPattern`** — Individual redaction pattern (name, regex, type, capture group, field pattern)

## How to Extend

### Adding a new Confabulous Code config field
1. Add the field to `UploadConfig` in `upload.go`
2. Add validation in `SaveUploadConfig()` if needed
3. Update the setup flow in `cmd/setup.go` to prompt for / set the field

### Adding a new hook type
Hook install/uninstall lives in `pkg/hookconfig` — see that package's README. The wiring into `cmd/` flows through `pkg/provider`'s `Provider` interface: `cmd/hooks.go` and `cmd/setup.go` call `p.InstallHooks()`, which delegates to `hookconfig` per provider.

### Adding a new bundled skill
1. Add a stub and a payload `text/template` in `skill_<name>.go`. Both execute against `skillTarget`; the stub must tell the agent to run `confab skills show <name> {{.Flags}}` and allow it in `allowed-tools`; every confab command in the payload that reads a backend must carry `{{.Flags}}` too. Provider differences live in the payload as template conditionals (`/retro` uses `.RawGlob` for the local raw-transcript lookup, rooted at the provider's state dir, and `.IsCodex` for the rollout wording; OpenCode and Cursor have no glob and go straight to `confab session download`, kata jvwq).
2. Add the skill to `bundledSkills` and `bundledSkillNames` in `bundled_skills.go`.
3. Keep path/layout decisions in `pkg/provider`; `pkg/config` only receives a state directory and provider name.
4. Add/update tests for Claude, Codex, and OpenCode installs so all provider paths stay covered.

## Invariants

- **Settings writes must use `AtomicUpdateSettings()`.** This provides read-modify-write with mtime-based optimistic locking and exponential backoff retry (max 10 attempts). Never read + write separately — concurrent Claude Code sessions will clobber each other.
- **Unchanged settings are never written.** `AtomicUpdateSettingsAt` compares the marshalled settings before and after `updateFn` and returns without writing (or creating the file/dir) when they are equal (kata 2n1f), so uninstalling with no confab hooks present leaves settings.json byte-identical.
- **Config file permissions:** `0600` for `~/.confab/config.json` (contains API key), `0600` for `~/.claude/settings.json`.
- **Directory permissions:** `0700` for `~/.confab/` and `~/.claude/` directories created by Confabulous Code. Restrictive permissions prevent other users on shared systems from reading config or API keys.
- **`GetDefaultRedactionPatterns()` pattern order matters.** More specific patterns (e.g., `sk-ant-api03-...`) must come before general ones (e.g., field-name-based patterns) to avoid partial matches.

## Design Decisions

**`ClaudeSettings` uses `map[string]any` instead of typed structs.** Claude Code's settings schema evolves rapidly and includes fields we don't manage. A typed struct would silently drop unknown fields on round-trip. The raw map preserves everything.

**Mtime-based optimistic locking instead of flock.** `AtomicUpdateSettings()` checks that the file's mtime hasn't changed between read and write. If it has, it retries with backoff. This is simpler than file locking, works cross-platform, and is sufficient for the infrequent writes that hooks installation involves.

**Bundled skills are a stub plus a binary-printed payload.** The installed file only points at `confab skills show`, so instruction changes ship with the binary and reach every provider without rewriting user files. Stub and payload render per provider from one `skillTarget`, since harnesses differ in local transcript layout. `InstallBundledSkills` installs the current bundle and touches nothing else in the skills dir.


## Testing

```bash
go test ./pkg/config/...
```

Tests cover atomic settings updates under concurrency, field preservation across round-trips, config validation, and bundled skill install/uninstall behavior. Hook install/uninstall tests live in `pkg/hookconfig`.

## Dependencies

**Uses:** `pkg/confabpath` (`~/.confab` path-builder for `getConfigPath`), `pkg/pathcanon` (binding keys, the dir baked into skill stubs), `pkg/utils` (`ShellSingleQuote` for skill commands), `pkg/logger` (logging from `config.go`, `skill_*.go`). `paths.go` deliberately does not import `pkg/provider` even though it owns parallel constants — `pkg/provider` imports `pkg/hookconfig`, which imports `pkg/config`. The duplicated `ClaudeStateDirEnv` constant must stay in sync between the two packages.

**Used by:** `cmd/` (setup, login, hooks, status), `pkg/daemon/` (state dir), `pkg/hookconfig/` (settings struct, atomic update, tool-name constants), `pkg/http/` (upload config), `pkg/loginit/` (`GetUploadConfig`, `ParseLogLevel`), `pkg/provider/` (provider paths, skills install), `pkg/redactor/` (redaction patterns), `pkg/sync/` (upload config)
