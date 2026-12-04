package cmd

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/spf13/cobra"
)

var (
	listSince        string
	listProviderName string
	listLocal        bool
	listWide         bool
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List local and uploaded sessions",
	Long: `List sessions on this machine joined with the sessions uploaded to your
Confabulous Code backend.

Each row is one session: on this machine only (CONFAB ID blank), uploaded from
another machine (LOCAL ID blank), or both. LAST ACTIVITY is the later of the
two. If the backend can't be used (not logged in, unreachable, or too old to
list sessions), list shows the local sessions and says why on stderr.

Without --provider, list covers every provider detected on this machine and
the backend's sessions for all providers. --since applies to both sides; a
session whose uploaded copy is older than the window shows no CONFAB ID.

LOCAL ID is a prefix (8 characters; 12 for Codex, 20 for OpenCode) that
'confab save --provider <name> <local-id>' accepts. CONFAB ID is an 8-character
prefix; use --wide for full IDs (e.g. for 'confab retro').

Examples:
  confab list                        # Local and backend sessions, all providers
  confab list --local                # Local sessions only (no backend)
  confab list --provider codex       # Codex sessions only
  confab list -s 5d                  # Sessions active in the last 5 days
  confab list --wide                 # Full IDs and longer titles`,
	RunE: func(cmd *cobra.Command, args []string) error {
		defer NotifyIfUpdateAvailable()
		return listSessions(listOptions{
			providerName: listProviderName,
			since:        listSince,
			local:        listLocal,
			wide:         listWide,
		})
	},
}

// listOptions carries list's flags.
type listOptions struct {
	providerName string // canonical provider; "" means every detected provider
	since        string // --since value; "" means no time filter
	local        bool   // --local: skip the backend
	wide         bool   // --wide: full IDs and the longer title cap
}

// localSession is a session scanned from this machine, tagged with the
// provider that found it.
type localSession struct {
	Provider string
	Info     provider.SessionInfo
}

// listRow is one row of list's table, holding full IDs and the untruncated
// title; printListTable shortens them for display.
type listRow struct {
	Provider     string
	LocalID      string // "" for a backend-only session
	ConfabID     string // "" for a local-only session
	Title        string
	LastActivity time.Time
}

// listSessions lists local sessions and, unless opts.local, joins in the
// default backend's sessions.
func listSessions(opts listOptions) error {
	window, err := parseSince(opts.since)
	if err != nil {
		return err
	}
	var cutoff time.Time // zero: no time filter
	if window > 0 {
		cutoff = time.Now().Add(-window)
	}

	local, err := scanLocalSessions(opts.providerName, cutoff)
	if err != nil {
		return err
	}

	var remote []ownedSession
	if !opts.local {
		remote, err = fetchOwnedSessions(opts.providerName, cutoff)
		if err != nil {
			fmt.Fprintf(os.Stderr, "backend sessions unavailable (%s); showing local only\n", oneLine(err.Error()))
			remote = nil
		}
	}

	rows := joinSessions(local, remote)
	if len(rows) == 0 {
		switch {
		case opts.since != "":
			fmt.Printf("No sessions found within the last %s\n", opts.since)
		case opts.providerName != "":
			fmt.Printf("No %s sessions found\n", opts.providerName)
		default:
			fmt.Println("No sessions found")
		}
		return nil
	}

	printListTable(rows, opts)
	return nil
}

// scanLocalSessions scans the named provider, or every detected provider when
// providerName is "", keeping sessions last modified after cutoff (zero keeps
// all). A named provider's scan error fails the command; a detected provider's
// is a one-line warning on stderr, and the other providers still list.
func scanLocalSessions(providerName string, cutoff time.Time) ([]localSession, error) {
	names := []string{providerName}
	if providerName == "" {
		names = provider.DetectInstalled()
	}

	var out []localSession
	for _, name := range names {
		p, err := provider.Get(name)
		if err != nil {
			return nil, err
		}
		sessions, err := p.ScanSessions()
		if err != nil {
			err = fmt.Errorf("failed to scan sessions: %w", err)
			if providerName != "" {
				return nil, err
			}
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %s\n", p.Name(), oneLine(err.Error()))
			continue
		}
		for _, s := range sessions {
			if cutoff.IsZero() || s.ModTime.After(cutoff) {
				out = append(out, localSession{Provider: p.Name(), Info: s})
			}
		}
	}
	return out, nil
}

// joinKey identifies a session across machine and backend: local session IDs
// are the backend's external_id, scoped by provider.
type joinKey struct{ provider, externalID string }

// joinSessions full-outer-joins local and backend sessions on (provider,
// external_id). A matched row takes the backend title when it has one and the
// later of the two activity times. Rows sort by last activity, newest first;
// ties break by provider in registry order, then local ID, then confab ID, so
// the order never depends on scan or backend order.
func joinSessions(local []localSession, remote []ownedSession) []listRow {
	rows := make([]listRow, 0, len(local)+len(remote))
	byKey := make(map[joinKey][]int, len(local))
	for _, l := range local {
		key := joinKey{l.Provider, l.Info.SessionID}
		byKey[key] = append(byKey[key], len(rows))
		rows = append(rows, listRow{
			Provider:     l.Provider,
			LocalID:      l.Info.SessionID,
			Title:        localTitle(l.Info),
			LastActivity: l.Info.ModTime,
		})
	}
	// The local rows as scanned, so a second backend match (legacy and
	// canonical provider rows share a key) merges with the local data only.
	localRows := append([]listRow(nil), rows...)

	for _, r := range remote {
		backendTitle := ""
		if r.Title != nil {
			backendTitle = strings.TrimSpace(*r.Title)
		}
		matches := byKey[joinKey{r.Provider, r.ExternalID}]
		if len(matches) == 0 {
			rows = append(rows, listRow{
				Provider:     r.Provider,
				ConfabID:     r.ID,
				Title:        backendTitle,
				LastActivity: r.LastActivityAt,
			})
			continue
		}
		for _, i := range matches {
			joined := localRows[i]
			joined.ConfabID = r.ID
			if backendTitle != "" {
				joined.Title = backendTitle
			}
			if r.LastActivityAt.After(joined.LastActivity) {
				joined.LastActivity = r.LastActivityAt
			}
			if rows[i].ConfabID == "" {
				rows[i] = joined
			} else {
				rows = append(rows, joined)
			}
		}
	}

	slices.SortFunc(rows, func(a, b listRow) int {
		return cmp.Or(
			b.LastActivity.Compare(a.LastActivity),
			cmp.Compare(providerRank(a.Provider), providerRank(b.Provider)),
			cmp.Compare(a.Provider, b.Provider),
			cmp.Compare(a.LocalID, b.LocalID),
			cmp.Compare(a.ConfabID, b.ConfabID),
		)
	})
	return rows
}

// providerRank is name's position in the provider registry; a name the
// registry doesn't know (a backend row from a newer CLI) sorts after all of
// them.
func providerRank(name string) int {
	names := provider.OrderedNames()
	if i := slices.Index(names, name); i >= 0 {
		return i
	}
	return len(names)
}

// localTitle is a local session's title: its summary, else its first user
// message.
func localTitle(info provider.SessionInfo) string {
	if info.Summary != "" {
		return info.Summary
	}
	return info.FirstUserMessage
}

// printListTable prints rows as PROVIDER | LOCAL ID | [CONFAB ID |] TITLE |
// LAST ACTIVITY (CONFAB ID only when the backend was asked), each column as
// wide as its widest value, then the save-hint footer.
func printListTable(rows []listRow, opts listOptions) {
	titleCap := 50
	if opts.wide {
		titleCap = 120
	}

	header := []string{"PROVIDER", "LOCAL ID"}
	if !opts.local {
		header = append(header, "CONFAB ID")
	}
	header = append(header, "TITLE", "LAST ACTIVITY")

	table := [][]string{header}
	for _, r := range rows {
		localID, confabID := r.LocalID, r.ConfabID
		if !opts.wide {
			localID, confabID = shortSessionID(r.Provider, localID), shortConfabID(confabID)
		}
		title := truncateCell(r.Title, titleCap)
		if title == "" {
			title = "-"
		}
		cells := []string{r.Provider, localID}
		if !opts.local {
			cells = append(cells, confabID)
		}
		cells = append(cells, title, formatDuration(time.Since(r.LastActivity)))
		table = append(table, cells)
	}

	widths := make([]int, len(header))
	for _, cells := range table {
		for j, c := range cells {
			widths[j] = max(widths[j], utf8.RuneCountInString(c))
		}
	}
	rule := make([]string, len(header))
	for j, w := range widths {
		rule[j] = strings.Repeat("-", w)
	}

	printTableLine(table[0], widths)
	printTableLine(rule, widths)
	for _, cells := range table[1:] {
		printTableLine(cells, widths)
	}

	name := opts.providerName
	if name == "" {
		name = "<name>"
	}
	fmt.Printf("\n%d session(s) found. Use 'confab save --provider %s <local-id>' to upload.\n", len(rows), name)
}

// printTableLine prints cells padded to widths with two spaces between
// columns and no padding after the last.
func printTableLine(cells []string, widths []int) {
	var b strings.Builder
	for j, c := range cells {
		if j > 0 {
			b.WriteString("  ")
		}
		b.WriteString(c)
		if j < len(cells)-1 {
			b.WriteString(strings.Repeat(" ", widths[j]-utf8.RuneCountInString(c)))
		}
	}
	fmt.Println(b.String())
}

// localIDWidths is the LOCAL ID prefix width per provider. Claude Code and
// Cursor IDs are random UUIDs, so 8 characters are distinct. Codex IDs are
// UUIDv7, whose first 12 characters (xxxxxxxx-xxx) cover the timestamp to
// ~16ms. OpenCode IDs are "ses_" plus a time-ordered value, so 20 = "ses_" +
// the 12-character time part + 4 random characters.
var localIDWidths = map[string]int{
	provider.NameClaudeCode: 8,
	provider.NameCursor:     8,
	provider.NameCodex:      12,
	provider.NameOpencode:   20,
}

// defaultIDWidth is the prefix width for Confab IDs (random UUIDv4s) and for
// any provider missing from localIDWidths.
const defaultIDWidth = 8

// shortSessionID returns the LOCAL ID shown by default: the provider's prefix
// width of id (a prefix 'confab save' resolves; an ambiguous one is reported,
// never guessed), or the whole id when it is shorter. It carries no
// truncation marker, so it can be copied as-is.
func shortSessionID(providerName, id string) string {
	width, ok := localIDWidths[providerName]
	if !ok {
		width = defaultIDWidth
	}
	return idPrefix(id, width)
}

// shortConfabID returns the CONFAB ID shown by default: its 8-character prefix.
func shortConfabID(id string) string {
	return idPrefix(id, defaultIDWidth)
}

// idPrefix returns the first n runes of id, or id when it is shorter.
func idPrefix(id string, n int) string {
	if utf8.RuneCountInString(id) <= n {
		return id
	}
	return string([]rune(id)[:n])
}

// displayID shortens id for a progress message: its 8-rune prefix, plus "..."
// only when that cut something.
func displayID(id string) string {
	if short := idPrefix(id, defaultIDWidth); short != id {
		return short + "..."
	}
	return id
}

// truncateCell prepares a string for one table cell: it collapses every run
// of whitespace (including newlines) to a single space, trims the ends, drops
// other control characters, and then keeps at most maxLen runes, ending in
// "..." when it had to cut. It counts runes, not bytes, so it never splits a
// multi-byte character. maxLen below 4 is treated as 4.
func truncateCell(s string, maxLen int) string {
	if maxLen < 4 {
		maxLen = 4
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen-3]) + "..."
}

// oneLine collapses every run of whitespace in s to one space, so an error
// (which may carry a multi-line response body) fits on one stderr line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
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
	listCmd.Flags().StringVar(&listProviderName, "provider", "", "Only this provider's sessions ("+provider.NamesHelp()+"); default: all detected providers")
	listCmd.Flags().BoolVar(&listLocal, "local", false, "List only sessions on this machine (don't contact the backend)")
	listCmd.Flags().BoolVar(&listWide, "wide", false, "Show full IDs and titles up to 120 characters")
	rootCmd.AddCommand(listCmd)
}
