package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// spawnDaemonFunc is the function used to spawn the daemon process.
// Overridable in tests.
var spawnDaemonFunc = spawnDaemonImpl

// daemonLaunchInput is the canonical wire format passed from a hook
// handler to a freshly-spawned daemon process (marshalled as the
// --bg-daemon argument). It is also the mutable spawn-side representation
// that hooks may mutate (e.g., after WalkUpToRoot resolves a Codex subagent
// to its root).
//
// The embedded provider.SessionStart is untagged, so its tagged fields are
// promoted into the same flat JSON object as before kata sw2j. The key names
// and omitempty behaviour are a cross-binary contract (an old hook can spawn
// a new daemon after an auto-update); spawn_wire_test.go pins them.
type daemonLaunchInput struct {
	Provider string `json:"provider"`
	provider.SessionStart
	// ConfigDir is the canonical provider config dir this session belongs to,
	// used to resolve the per-(provider, dir) backend binding (kata hpec).
	// Empty means the default binding (top-level config) — set empty by the
	// no-bindings short-circuit and by providers/sessions with no custom dir.
	// buildStandardLaunchArgs sets it after the walk-up (configDirForHook).
	ConfigDir string `json:"config_dir,omitempty"`
}

// maybeSpawnDaemon checks whether a daemon should be spawned for the
// (provider, session) pair. Returns true if a fresh daemon was spawned;
// false if one was already running or the provider gate refused. The
// caller pre-fills launch from ParseSessionHook plus any WalkUpToRoot
// rewrites, so the gate sees the root session; this function sets
// ParentPID + Provider before spawn.
//
// For OpenCode, TranscriptPath is empty at spawn time — the daemon
// resolves the SQLite DB path internally and materializes the transcript.
// The file-based providers' ParseSessionHook guarantees a validated path.
func maybeSpawnDaemon(p provider.Provider, launch *daemonLaunchInput) (bool, error) {
	if !p.ShouldSpawnForInput(launch.SessionStart) {
		logger.Info("Skipping %s daemon: provider gate refused (session_id=%s)",
			p.Name(), launch.ExternalID)
		return false, nil
	}

	existingState, err := daemon.LoadStateForProvider(p.Name(), launch.ExternalID)
	if err != nil {
		logger.Warn("Error checking existing %s state: %v", p.Name(), err)
	}
	if existingState != nil && existingState.IsDaemonRunning() {
		logger.Info("%s daemon already running: pid=%d", p.Name(), existingState.PID)
		p.OnAlreadyRunning(launch.ExternalID)
		return false, nil
	}

	launch.Provider = p.Name()
	// CF-549 M1: prefer plugin-provided ParentPID (authoritative for
	// OpenCode, where the plugin runs inside opencode's Bun process and
	// knows process.pid directly). Always also walk the process tree so we
	// can spot drift in FindParentPID before it bites in production. The
	// walk return is used only when the plugin didn't provide a PID.
	walkedPID := p.FindParentPID()
	if launch.ParentPID == 0 {
		launch.ParentPID = walkedPID
	} else if walkedPID != 0 && walkedPID != launch.ParentPID {
		logger.Warn("ParentPID mismatch for %s session %s: plugin=%d walked=%d; trusting plugin",
			p.Name(), launch.ExternalID, launch.ParentPID, walkedPID)
	}

	if err := spawnDaemonFunc(launch); err != nil {
		return false, fmt.Errorf("failed to spawn %s daemon: %w", p.Name(), err)
	}
	logger.Info("%s daemon spawned successfully", p.Name())
	return true, nil
}

// spawnDaemonImpl starts a detached daemon process and writes initial
// state. The state file is written immediately after the process starts
// so no race window exists where another hook could spawn a duplicate.
func spawnDaemonImpl(launch *daemonLaunchInput) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	launchJSON, err := json.Marshal(launch)
	if err != nil {
		return fmt.Errorf("failed to serialize daemon launch input: %w", err)
	}

	cmd := exec.Command(executable, "hook", "session-start",
		"--provider", launch.Provider, "--bg-daemon", string(launchJSON))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	devNull, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull

	if devNull != nil {
		defer devNull.Close()
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start daemon: %w", err)
	}

	state := daemon.NewStateForProvider(launch.Provider, launch.ExternalID,
		launch.TranscriptPath, launch.CWD, launch.ParentPID)
	state.PID = cmd.Process.Pid
	if err := state.Save(); err != nil {
		logger.Warn("Failed to save initial state: %v", err)
	}

	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("failed to release daemon: %w", err)
	}
	return nil
}
