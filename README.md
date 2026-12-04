# confab

`confab` is the CLI for Confabulous Code. Sync and explore Claude Code, Codex, OpenCode, and Cursor sessions. Connect `confab` to your Confabulous Code backend to capture transcripts in real time for exploration, sharing, and analysis.

Your `claude`, `codex`, `opencode`, and `cursor` workflows stay unchanged.

User guides and the full command reference are at [code-docs.confabulous.dev](https://code-docs.confabulous.dev/cli/overview/).

![How Confabulous Code works](docs/how-it-works.svg)

## Install

Supported on macOS and Linux.

```bash
curl -fsSL https://raw.githubusercontent.com/ConfabulousDev/confab/main/install.sh | bash
# Follow the instructions to add confab to your PATH
confab setup --backend-url https://confab.yourcompany.com
```

`confab setup` detects providers (`claude`, `codex`, `opencode`, `cursor-agent` on `PATH`, or a present state dir such as `~/.cursor`) and wires each one. Claude Code, Codex, OpenCode, and Cursor sessions sync in the same setup pass.

## Connect to Your Backend

```bash
# Initial setup: backend, auth, hooks, bundled skills
confab setup --backend-url https://confab.yourcompany.com

# Login separately (if already set up)
confab login --backend-url https://confab.yourcompany.com

# Check connection and hook status
confab status

# Logout
confab logout
```

## Self-Hosting the Backend

To deploy your own Confabulous Code backend, see the [deployment guide](https://code-docs.confabulous.dev/self-hosting/deploy/) and [confab-web](https://github.com/ConfabulousDev/confab-web).

## Usage

### Sync Mode (Default)

Sessions are synced incrementally while you work:

```bash
# Install sync hooks (done automatically by setup)
confab hooks add

# View running sync daemons
confab sync status

# Remove hooks
confab hooks remove

# Pause / resume automatic sync (stops running daemons; hooks stay installed)
confab disable
confab enable
```

The sync daemon uploads transcript chunks while you work, reducing data loss if the session exits unexpectedly.

### List Sessions

```bash
# Sessions on this machine joined with the ones on your backend, all providers
confab list

# Only one provider (claude-code, codex, opencode, or cursor)
confab list --provider claude-code

# Only sessions on this machine; the backend is not contacted
confab list --local

# Only sessions active recently (units: w, d, h, m)
confab list -s 2w     # Sessions active in the last 2 weeks
confab list -s 12h    # Sessions active in the last 12 hours

# Full IDs and longer titles
confab list --wide
```

The table has PROVIDER, LOCAL ID, CONFAB ID, TITLE and LAST ACTIVITY columns. A session that is only on this machine has no CONFAB ID; one uploaded from another machine has no LOCAL ID. `--local` drops the CONFAB ID column. If the backend can't be reached (not logged in, offline, or too old to list sessions), `confab list` shows the local sessions and prints the reason on stderr.

LOCAL ID is an ID prefix (8 characters; 12 for Codex, 20 for OpenCode); pass it as-is to `confab save --provider <name> <local-id>`. CONFAB ID is an 8-character prefix; use `--wide` for the full ID, e.g. for `confab retro`.

`--since` filters both sides, so a session that is active locally but whose uploaded copy is older than the window shows no CONFAB ID.

### Manual Upload

```bash
# Upload specific sessions by ID (use IDs from 'confab list')
confab save --provider claude-code abc123de

# Upload multiple sessions
confab save --provider claude-code abc123de f9e8d7c6
```

### Redaction

Sensitive data is automatically redacted before uploading. Redaction is enabled by default during `confab setup`.

Built-in patterns detect common secrets (API keys, private keys, JWT tokens, database passwords, and more) without any configuration.

See [Redaction](REDACTION.md) for configuration details.

## Codex

Confabulous Code supports Codex alongside Claude Code. `confab setup` detects Codex (`codex` on `PATH` or `~/.codex` present) and wires Codex hooks automatically. Use `--provider codex` to configure only Codex.

```bash
# Auto-detect: wires every detected provider
confab setup --backend-url https://confab.yourcompany.com

# Codex-only (explicit override)
confab setup --provider codex --backend-url https://confab.yourcompany.com

# List Codex sessions
confab list --provider codex

# Upload a specific Codex session
confab save --provider codex <id>
```

Codex stores rollouts under `~/.codex/sessions/<yyyy>/<mm>/<dd>/rollout-*.jsonl`. Confabulous Code uses Codex's local SQLite state to walk subagent trees and sync descendant rollouts as sidechain files under the root session.

### Caveats

- Bundled skills (`/retro`) install for Claude Code, Codex, OpenCode, and Cursor. The installed `SKILL.md` is a short stub; the agent runs `confab skills show retro --provider <name>` to get the instructions, so they always match your confab version. Each session start refreshes the stub.
- GitHub commit/PR linking is wired for Claude Code, Codex, and Cursor. Claude also supports the GitHub MCP PR matcher; Codex uses Bash hooks.
- Codex sync daemons shut down via parent-process liveness, not a `SessionEnd`/`Stop` hook.

## OpenCode

Confabulous Code supports OpenCode alongside Claude Code and Codex. `confab setup` detects OpenCode (`opencode` on `PATH` or `~/.config/opencode` present) and wires it automatically. Use `--provider opencode` to configure only OpenCode.

```bash
# Auto-detect: wires every detected provider
confab setup --backend-url https://confab.yourcompany.com

# OpenCode-only (explicit override)
confab setup --provider opencode --backend-url https://confab.yourcompany.com
```

OpenCode has no on-disk transcript file — session data lives in a local SQLite database (`~/.local/share/opencode/opencode.db`, or under `$XDG_DATA_HOME`). Confabulous Code does not edit OpenCode's config; instead `setup` installs a small TypeScript plugin into `~/.config/opencode/plugins/` that starts and stops the sync daemon on session lifecycle events. The daemon reads the SQLite database, materializes each session into a local transcript file, and uploads it through the same incremental, redacted pipeline as the other providers.

### Caveats

- **No GitHub commit/PR linking.** The bidirectional GitHub linking wired for Claude Code, Codex, and Cursor is not available for OpenCode.
- **One daemon per root session.** OpenCode subagent sessions don't spawn their own daemon; the root session's daemon syncs them as sidechain files under the root session.
- **Plugin-based install.** Lifecycle is driven by the installed plugin (not an OpenCode-native hook system). The daemon also monitors the parent OpenCode process and exits if it dies.
- Bundled skills (`/retro`) install under `~/.config/opencode/skills/`.

## Cursor

Confabulous Code supports Cursor — both the `cursor-agent` CLI and the Cursor desktop IDE. `confab setup` detects Cursor when `cursor-agent` is on `PATH` **or** the `~/.cursor` state dir is present (so IDE-only users are detected too) and wires it automatically. Use `--provider cursor` to configure only Cursor.

```bash
# Auto-detect: wires every detected provider
confab setup --backend-url https://confab.yourcompany.com

# Cursor-only (explicit override)
confab setup --provider cursor --backend-url https://confab.yourcompany.com
```

Cursor writes per-session transcripts to disk at `~/.cursor/projects/<workspace>/agent-transcripts/<id>/<id>.jsonl`. `confab setup` installs `sessionStart`, `sessionEnd`, `preToolUse`, and `postToolUse` hooks into `~/.cursor/hooks.json` (merging into any user-authored hooks). Subagent transcripts live beside the root under `subagents/<id>.jsonl` and sync as `file_type=agent` sidechain files under the root session, through the same incremental, redacted pipeline as the other providers.

### Caveats

- **No tool results.** Cursor's transcript records prompts, assistant text, and tool *calls* but not tool *results*, so synced Cursor sessions show no tool outputs.
- **Hybrid shutdown.** The CLI fires `sessionEnd` reliably, but the IDE only fires it on window/app close (not per chat-tab). The daemon's parent-PID liveness on the shared `Cursor.app` process is the primary IDE shutdown — a long IDE session with several chats keeps per-session daemons alive (still syncing incrementally) until the window closes.
- Bundled skills (`/retro`) install under `~/.cursor/skills/`.

## Uninstalling

```bash
confab uninstall          # asks for confirmation; --yes to skip
```

This stops every running sync daemon, turns automatic sync off, and removes Confabulous Code's hooks, OpenCode plugin and skills from every provider (including Claude Code dirs set up with `--config-dir`). Your own hooks and settings are left as they were. It keeps `~/.confab` (credentials, logs, settings) and the binary, and prints the command to delete the binary plus any `*.confab-backup-*` files earlier installs left. Agent sessions that were already open keep calling their hooks, which do nothing while sync is off. Run `confab setup` to reinstall; it turns sync back on.

## Configuration

| File | Purpose |
|------|---------|
| `~/.confab/config.json` | Backend URL, API key, per-config-dir backend bindings, redaction, log level, auto-update and `sync_disabled` settings |
| `~/.confab/logs/confab.log` | Operation logs (auto-rotated, 14 day retention) |

## Environment Variables

| Variable | Default | Purpose |
|----------|---------|---------|
| `CONFAB_CLAUDE_DIR` | `~/.claude` | Override the Claude Code state directory |
| `CONFAB_CODEX_DIR` | `~/.codex` | Override the Codex state directory |
| `CONFAB_CODEX_STATE_DB` | highest-numbered `~/.codex/state_*.sqlite` | Override the Codex SQLite state database location |
| `CONFAB_OPENCODE_CONFIG_DIR` | `~/.config/opencode` | Override the OpenCode config directory (plugin + skills) |
| `CONFAB_OPENCODE_DB` | `$XDG_DATA_HOME/opencode/opencode.db`, else `~/.local/share/opencode/opencode.db` | Override the OpenCode SQLite database location |
| `CONFAB_CURSOR_DIR` | `~/.cursor` | Override the Cursor state directory (hooks + skills + transcripts) |
| `CONFAB_CONFIG_PATH` | `~/.confab/config.json` | Config file location |
| `CONFAB_LOG_DIR` | `~/.confab/logs` | Log directory |
| `CONFAB_SYNC_INTERVAL_MS` | `30000` | Daemon sync interval (also the OpenCode collector poll interval) |
| `CONFAB_SYNC_JITTER_MS` | `0` | Maximum random jitter added to each sync interval |
| `CONFAB_DISABLE_LINK_FROM_GITHUB` | unset | Any non-empty value disables GitHub commit/PR linking |

## Developer Docs

Each package has a README with extension guides, invariants, and design decisions:

- [`cmd/`](cmd/README.md) — CLI commands and hook handlers
- [`pkg/`](pkg/README.md) — Package index and dependency map
  - [`confabpath`](pkg/confabpath/README.md), [`config`](pkg/config/README.md), [`daemon`](pkg/daemon/README.md), [`git`](pkg/git/README.md), [`hookconfig`](pkg/hookconfig/README.md), [`http`](pkg/http/README.md), [`logger`](pkg/logger/README.md), [`pathcanon`](pkg/pathcanon/README.md), [`provider`](pkg/provider/README.md), [`redactor`](pkg/redactor/README.md), [`sync`](pkg/sync/README.md), [`types`](pkg/types/README.md)

See also [`CLAUDE.md`](CLAUDE.md) for AI-oriented architecture notes and development practices.

## Development

```bash
make build
go test ./...
```

### Building from Source

```bash
git clone https://github.com/ConfabulousDev/confab.git
cd confab
make build
./confab install
# Follow the instructions to add confab to your PATH
confab setup --backend-url https://confab.yourcompany.com
```

## License

MIT
