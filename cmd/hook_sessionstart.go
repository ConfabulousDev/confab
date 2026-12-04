package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/utils"
	"github.com/spf13/cobra"
)

// maxSyncEnvMS bounds CONFAB_SYNC_INTERVAL_MS / CONFAB_SYNC_JITTER_MS (1 hour).
const maxSyncEnvMS = 3600000

var bgDaemonData string // Hidden flag for daemon mode

var hookSessionStartCmd = &cobra.Command{
	Use:   "session-start",
	Short: "Handle SessionStart hook events",
	Long: `Handle SessionStart hook events.

This command is called by the SessionStart hook configured in each
provider's settings file. It starts a background sync daemon that
uploads session transcripts incrementally.

When called from a hook, it reads session info from stdin and spawns a
background daemon process. Provider is selected via --provider.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if bgDaemonData != "" {
			return runDaemon(bgDaemonData)
		}
		return sessionStartFromHook()
	},
}

func init() {
	hookCmd.AddCommand(hookSessionStartCmd)
	hookSessionStartCmd.Flags().StringVar(&bgDaemonData, "bg-daemon", "", "")
	hookSessionStartCmd.Flags().MarkHidden("bg-daemon")
}

func sessionStartFromHook() error {
	return sessionStartFromReader(os.Stdin, os.Stdout)
}

// sessionStartFromReader is the unified SessionStart handler.
// Provider selection comes from the --provider flag (hookProviderName).
func sessionStartFromReader(r io.Reader, w io.Writer) error {
	providerName, err := provider.NormalizeName(hookProviderName)
	if err != nil {
		return err
	}
	p, err := provider.Get(providerName)
	if err != nil {
		return err
	}

	logger.Info("Starting %s sync daemon (hook mode)", p.Name())

	// CF-549 F-up A: opportunistic cleanup of stale state files left by
	// crashed/killed daemons. Provider-agnostic; runs in a goroutine so it
	// can't slow the interactive hook. Failures are debug-level (cleanup
	// is best-effort).
	go func() {
		if reaped, rerr := daemon.ReapStaleStates(); rerr != nil {
			logger.Debug("reaper: %v", rerr)
		} else if reaped > 0 {
			logger.Info("reaper: cleaned %d stale state files", reaped)
		}
	}()

	AutoUpdateIfNeeded()

	defer func() { _ = p.WriteHookResponse(w, false, "") }()

	fmt.Fprintf(os.Stderr, "=== Confabulous Code: Starting %s Sync Daemon ===\n\n", p.Name())

	// Every provider reads its payload from stdin: Claude/Codex/Cursor via
	// their native hook systems, OpenCode via the TS plugin.
	launch, err := buildStandardLaunchArgs(p, r)
	// Refresh the skills even when the input is unusable: the refresh only
	// needs the session's config dir, which defaults when it can't be derived.
	configDir := ""
	if launch != nil {
		configDir = launch.ConfigDir
	}
	refreshSkills(p.Name(), configDir)
	if err != nil {
		logger.ErrorPrint("Error reading %s hook input: %v", p.Name(), err)
		return nil
	}

	fmt.Fprintf(os.Stderr, "Provider: %s\nSession:  %s\n",
		p.Name(), utils.TruncateSecret(launch.ExternalID, 8, 0))
	if launch.TranscriptPath != "" {
		fmt.Fprintf(os.Stderr, "Path:     %s\n", launch.TranscriptPath)
	}
	fmt.Fprintf(os.Stderr, "\n")

	spawned, err := maybeSpawnDaemon(p, launch)
	if err != nil {
		logger.ErrorPrint("Error spawning %s daemon: %v", p.Name(), err)
		return nil
	}
	if spawned {
		fmt.Fprintf(os.Stderr, "%s sync daemon started in background\n", p.Name())
	} else {
		fmt.Fprintf(os.Stderr, "%s sync daemon already running\n", p.Name())
	}

	return nil
}

// refreshSkills installs the bundled skill stubs for the session's provider
// into its config dir (configDir "" is the provider's default dir), so every
// SessionStart brings them up to date with this confab version. Failures are
// logged, never fatal: the hook must still start the daemon.
func refreshSkills(providerName, configDir string) {
	p, err := provider.GetWithDir(providerName, configDir)
	if err == nil {
		err = provider.InstallSkills(p)
	}
	if err != nil {
		logger.Warn("Failed to refresh %s skills on SessionStart: %v", providerName, err)
	}
}

// buildStandardLaunchArgs parses the session-start payload with the
// provider's ParseSessionHook (which validates the transcript path for the
// file-based providers and resolves OpenCode's cwd/parent from its DB),
// resolves subagent rollouts to roots when applicable, and derives the
// config dir. Shared by every provider's SessionStart and by Claude's
// UserPromptSubmit so all spawn paths validate identically (kata zeqq, sw2j).
func buildStandardLaunchArgs(p provider.Provider, r io.Reader) (*daemonLaunchInput, error) {
	ss, err := p.ParseSessionHook(r)
	if err != nil {
		return nil, err
	}

	launch := &daemonLaunchInput{Provider: p.Name(), SessionStart: ss}

	if launch.ExternalID != "" {
		rootID, rootPath, _ := p.WalkUpToRoot(launch.ExternalID)
		if rootID != "" && rootID != launch.ExternalID {
			logger.Info("%s SessionStart resolved to root: firing=%s root=%s rollout=%s",
				p.Name(), launch.ExternalID, rootID, rootPath)
			launch.ExternalID = rootID
			if rootPath != "" {
				launch.TranscriptPath = rootPath
			}
		}
	}

	// Resolve the per-(provider, dir) backend binding (kata hpec). Claude
	// derives its config dir from the transcript path; other providers are
	// not wired yet, so they leave ConfigDir empty (default binding).
	launch.ConfigDir = configDirForHook(p.Name(), launch.TranscriptPath)
	return launch, nil
}

// configDirForHook returns the canonical config dir a Claude hook's session
// belongs to, or "" for the default binding. It short-circuits to "" when no
// bindings exist (pure single-dir users skip derivation entirely) and when
// derivation fails (caller falls back to the default binding). Non-Claude
// providers always get "" — their --config-dir support is a fast-follow.
func configDirForHook(providerName, transcriptPath string) string {
	if providerName != provider.NameClaudeCode || transcriptPath == "" {
		return ""
	}
	has, err := config.HasBindings(provider.NameClaudeCode)
	if err != nil || !has {
		return ""
	}
	dir, err := provider.ClaudeCode{}.ConfigDirFromTranscript(transcriptPath)
	if err != nil {
		logger.Warn("config-dir derivation failed for %q: %v; using default binding", transcriptPath, err)
		return ""
	}
	return dir
}

// uploadConfigForHook returns the effective upload config for a tool-use hook,
// honoring the per-(provider, dir) backend binding derived from the transcript
// path (kata hpec). Falls back to the default config for non-Claude providers,
// when no bindings exist, or when derivation fails. A derived custom dir with
// no stored binding returns ErrNoBinding (leak-free) so the caller skips
// linking rather than pointing at the wrong backend.
func uploadConfigForHook(p provider.Provider, transcriptPath string) (*config.UploadConfig, error) {
	// A "" config dir (default or short-circuited) collapses to the default
	// binding via BindingFor, so GetUploadConfigFor returns the top-level
	// config — no special case needed.
	dir := configDirForHook(p.Name(), transcriptPath)
	return config.GetUploadConfigFor(provider.BindingFor(p.Name(), dir))
}

// parseSyncEnvConfig reads sync configuration from environment variables.
//
//   - CONFAB_SYNC_INTERVAL_MS: sync interval in milliseconds (e.g., "2000")
//   - CONFAB_SYNC_JITTER_MS: jitter in milliseconds (e.g., "0" to disable)
func parseSyncEnvConfig() (interval, jitter time.Duration) {
	interval = daemon.DefaultSyncInterval
	if envInterval := os.Getenv("CONFAB_SYNC_INTERVAL_MS"); envInterval != "" {
		if ms, err := strconv.Atoi(envInterval); err == nil && ms > 0 && ms <= maxSyncEnvMS {
			interval = time.Duration(ms) * time.Millisecond
		}
	}
	if envJitter := os.Getenv("CONFAB_SYNC_JITTER_MS"); envJitter != "" {
		if ms, err := strconv.Atoi(envJitter); err == nil && ms >= 0 && ms <= maxSyncEnvMS {
			jitter = time.Duration(ms) * time.Millisecond
		}
	}
	return
}

// runDaemon decodes a daemonLaunchInput from JSON and runs the daemon
// loop. The launch struct is now the only wire format — Phase 1's
// Claude-only fallback parse branch is gone.
func runDaemon(hookInputJSON string) error {
	logger.Info("Daemon process starting")

	var launch daemonLaunchInput
	if err := json.Unmarshal([]byte(hookInputJSON), &launch); err != nil {
		return fmt.Errorf("failed to parse daemon launch input: %w", err)
	}
	providerName, err := provider.NormalizeName(launch.Provider)
	if err != nil {
		return err
	}
	syncInterval, syncJitter := parseSyncEnvConfig()
	cfg := daemon.Config{
		Provider:           providerName,
		ExternalID:         launch.ExternalID,
		TranscriptPath:     launch.TranscriptPath,
		CWD:                launch.CWD,
		ConfigDir:          launch.ConfigDir,
		Model:              launch.Model,
		ParentPID:          launch.ParentPID,
		SyncInterval:       syncInterval,
		SyncIntervalJitter: syncJitter,
	}
	d := daemon.New(cfg)
	return d.Run(context.Background())
}
