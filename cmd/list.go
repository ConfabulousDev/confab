package cmd

import (
	"fmt"
	"time"

	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/utils"
	"github.com/spf13/cobra"
)

var listSince string
var listProviderName string

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List local sessions",
	Long: `List local sessions for the selected provider.

Shows the first 8 characters of each session ID, the title/summary, and the
last activity time. The ID prefix can be passed as-is to
'confab save --provider <name> <id>'.

Examples:
  confab list --provider claude-code        # List Claude Code sessions
  confab list --provider codex              # List Codex sessions
  confab list --provider claude-code -s 5d  # Sessions active in the last 5 days`,
	RunE: func(cmd *cobra.Command, args []string) error {
		defer NotifyIfUpdateAvailable()
		p, err := provider.Get(listProviderName)
		if err != nil {
			return err
		}
		return listSessions(p, listSince)
	},
}

// listSessions scans and displays all local sessions for the given provider.
func listSessions(p provider.Provider, since string) error {
	sessions, err := scanAndFilterSessions(p, since)
	if err != nil {
		return err
	}

	if len(sessions) == 0 {
		if since != "" {
			fmt.Printf("No sessions found within the last %s\n", since)
		} else {
			fmt.Printf("No %s sessions found\n", p.Name())
		}
		return nil
	}

	printSessionTable(p, sessions)
	return nil
}

// printSessionTable displays sessions in a formatted table.
func printSessionTable(p provider.Provider, sessions []provider.SessionInfo) {
	fmt.Printf("%-8s  %-50s  %s\n", "ID", "TITLE", "LAST ACTIVITY")
	fmt.Printf("%-8s  %-50s  %s\n", "--------", "--------------------------------------------------", "-------------")

	for _, session := range sessions {
		id, title, activity := formatSessionRow(session)
		fmt.Printf("%-8s  %-50s  %s\n", id, title, activity)
	}

	fmt.Printf("\n%d session(s) found. Use 'confab save --provider %s <id>' to upload.\n", len(sessions), p.Name())
}

// shortSessionIDLen is the width of list's ID column.
const shortSessionIDLen = 8

// shortSessionID returns the ID shown in list's ID column: the first 8
// characters (an ID prefix 'confab save' resolves; an ambiguous one is
// reported, never guessed), or the whole ID when it is shorter. It carries no
// truncation marker, so it can be copied as-is.
func shortSessionID(id string) string {
	if len(id) <= shortSessionIDLen {
		return id
	}
	return id[:shortSessionIDLen]
}

// formatSessionRow formats a single session for display.
func formatSessionRow(session provider.SessionInfo) (id, title, activity string) {
	id = shortSessionID(session.SessionID)

	displayTitle := session.Summary
	if displayTitle == "" {
		displayTitle = session.FirstUserMessage
	}

	if displayTitle != "" {
		title = utils.TruncateEnd(displayTitle, 50)
	} else {
		title = "-"
	}

	activity = formatDuration(time.Since(session.ModTime))
	return id, title, activity
}

// formatDuration formats a duration as a human-readable relative time.
func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func init() {
	listCmd.Flags().StringVarP(&listSince, "since", "s", "", "Only sessions active within this long ago (e.g. 2w, 5d, 12h, 30m)")
	listCmd.Flags().StringVar(&listProviderName, "provider", "", "Provider to list sessions from (claude-code, codex, cursor, or opencode)")
	listCmd.MarkFlagRequired("provider")
	rootCmd.AddCommand(listCmd)
}
