package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ConfabulousDev/confab/pkg/daemon"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/spf13/cobra"
)

var hookSessionEndCmd = &cobra.Command{
	Use:   "session-end",
	Short: "Handle SessionEnd hook events",
	Long: `Handle SessionEnd hook events.

This command is called by the provider's session-end hook. It reads the
session payload from stdin and signals the sync daemon to perform a final
sync and shut down gracefully.

Callers:
  Claude Code  SessionEnd hook in ~/.claude/settings.json
  Cursor       sessionEnd hook in ~/.cursor/hooks.json
  OpenCode     the Confabulous Code plugin's dispose hook (session_id only)

Codex is not supported: it fires Stop at every agent/turn boundary, so a
Stop-driven shutdown would prematurely kill the root sync daemon. Codex
daemons shut down via parent-process liveness instead.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return sessionEndFromReader(os.Stdin, os.Stdout)
	},
}

func init() {
	hookCmd.AddCommand(hookSessionEndCmd)
}

// sessionEndFromReader handles a session-end hook for --provider: it parses
// the payload with the provider's ParseSessionEnd and stops that provider's
// daemon, forwarding the session_end event (if any) through the daemon inbox.
// The hook response goes to w on every path once parsing was attempted
// (Claude JSON, Cursor {}, OpenCode nothing). A provider that installs no
// session-end hook (Codex) fails with empty stdout.
func sessionEndFromReader(r io.Reader, w io.Writer) error {
	p, err := provider.Get(hookProviderName)
	if err != nil {
		return err
	}
	end, err := p.ParseSessionEnd(r)
	if errors.Is(err, provider.ErrSessionEndNotUsed) {
		return err
	}

	logger.Info("Stopping sync daemon (hook mode)")

	// Always output a valid hook response, even on error.
	defer func() { _ = p.WriteHookResponse(w, false, "") }()

	fmt.Fprintln(os.Stderr, "=== Confabulous Code: Stopping Sync Daemon ===")
	fmt.Fprintln(os.Stderr)

	if err != nil {
		logger.ErrorPrint("Error reading %s session-end input: %v", p.Name(), err)
		return nil
	}

	// Signal daemon to stop (it will do final sync in background)
	if err := daemon.StopDaemonForProvider(p.Name(), end.ExternalID, end.Event); err != nil {
		logger.Warn("Could not stop daemon: %v", err)
		fmt.Fprintf(os.Stderr, "Note: %v\n", err)
	} else {
		fmt.Fprintln(os.Stderr, "Daemon signaled to stop (final sync in background)")
	}

	return nil
}
