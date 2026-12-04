package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/provider"
)

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		name     string
		duration time.Duration
		expected string
	}{
		{"seconds", 30 * time.Second, "30s ago"},
		{"minutes", 5 * time.Minute, "5m ago"},
		{"hours", 3 * time.Hour, "3h ago"},
		{"days", 48 * time.Hour, "2d ago"},
		{"mixed hours and minutes shows just hours", 2*time.Hour + 30*time.Minute, "2h ago"},
		{"just under a minute", 59 * time.Second, "59s ago"},
		{"just under an hour", 59 * time.Minute, "59m ago"},
		{"just under a day", 23 * time.Hour, "23h ago"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatDuration(tt.duration)
			if result != tt.expected {
				t.Errorf("formatDuration(%v) = %q, want %q", tt.duration, result, tt.expected)
			}
		})
	}
}

// localClaude wraps a Claude SessionInfo as a scanned local session.
func localClaude(info provider.SessionInfo) localSession {
	return localSession{Provider: provider.NameClaudeCode, Info: info}
}

// joinSessions: title precedence is backend title, then local summary, then
// local first user message; with none the title is empty.
func TestJoinSessions_TitlePrecedence(t *testing.T) {
	now := time.Now()
	backendTitle := "Backend title"
	tests := []struct {
		name   string
		local  provider.SessionInfo
		remote *ownedSession
		want   string
	}{
		{"backend title wins over local summary",
			provider.SessionInfo{SessionID: "a", Summary: "Local summary", FirstUserMessage: "msg", ModTime: now},
			&ownedSession{ID: "x", ExternalID: "a", Provider: "claude-code", Title: &backendTitle, LastActivityAt: now},
			"Backend title"},
		{"null backend title falls back to local summary",
			provider.SessionInfo{SessionID: "a", Summary: "Local summary", FirstUserMessage: "msg", ModTime: now},
			&ownedSession{ID: "x", ExternalID: "a", Provider: "claude-code", LastActivityAt: now},
			"Local summary"},
		{"empty backend title falls back to local first message",
			provider.SessionInfo{SessionID: "a", FirstUserMessage: "Help me refactor", ModTime: now},
			&ownedSession{ID: "x", ExternalID: "a", Provider: "claude-code", Title: new(string), LastActivityAt: now},
			"Help me refactor"},
		{"local only: summary over first message",
			provider.SessionInfo{SessionID: "a", Summary: "The summary", FirstUserMessage: "The user message", ModTime: now},
			nil, "The summary"},
		{"local only: no title is empty",
			provider.SessionInfo{SessionID: "a", ModTime: now},
			nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var remote []ownedSession
			if tt.remote != nil {
				remote = []ownedSession{*tt.remote}
			}
			rows := joinSessions([]localSession{localClaude(tt.local)}, remote)
			if len(rows) != 1 {
				t.Fatalf("want 1 joined row, got %d: %+v", len(rows), rows)
			}
			if rows[0].Title != tt.want {
				t.Errorf("title = %q, want %q", rows[0].Title, tt.want)
			}
		})
	}
}

// joinSessions is a full outer join on (provider, external_id), sorted by
// the later of local and backend activity, most recent first.
func TestJoinSessions_OuterJoinSortedByLatestActivity(t *testing.T) {
	now := time.Now()
	local := []localSession{
		localClaude(provider.SessionInfo{SessionID: "matched", ModTime: now.Add(-10 * time.Hour)}),
		localClaude(provider.SessionInfo{SessionID: "local-only", ModTime: now.Add(-1 * time.Hour)}),
		{Provider: provider.NameCodex, Info: provider.SessionInfo{SessionID: "same-id", ModTime: now.Add(-5 * time.Hour)}},
	}
	remote := []ownedSession{
		{ID: "confab-matched", ExternalID: "matched", Provider: "claude-code", LastActivityAt: now.Add(-30 * time.Minute)},
		{ID: "confab-remote", ExternalID: "remote-only", Provider: "cursor", LastActivityAt: now.Add(-3 * time.Hour)},
		{ID: "confab-other-provider", ExternalID: "same-id", Provider: "claude-code", LastActivityAt: now.Add(-20 * time.Hour)},
	}
	rows := joinSessions(local, remote)

	type got struct{ provider, local, confab string }
	want := []got{
		{"claude-code", "matched", "confab-matched"}, // backend time (-30m) wins over local (-10h)
		{"claude-code", "local-only", ""},
		{"cursor", "", "confab-remote"},
		{"codex", "same-id", ""}, // same external_id, different provider: no match
		{"claude-code", "", "confab-other-provider"},
	}
	if len(rows) != len(want) {
		t.Fatalf("want %d rows, got %d: %+v", len(want), len(rows), rows)
	}
	for i, w := range want {
		g := got{rows[i].Provider, rows[i].LocalID, rows[i].ConfabID}
		if g != w {
			t.Errorf("row %d = %+v, want %+v", i, g, w)
		}
	}
	if !rows[0].LastActivity.Equal(now.Add(-30 * time.Minute)) {
		t.Errorf("matched LastActivity = %v, want the later backend time", rows[0].LastActivity)
	}
}

func TestListSessions_Integration(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("CONFAB_CLAUDE_DIR", tmpDir)

	projectsDir := filepath.Join(tmpDir, "projects")
	project1 := filepath.Join(projectsDir, "test-project")
	os.MkdirAll(project1, 0755)

	session1Content := `{"type":"user","message":{"content":"Fix the auth bug"}}
{"type":"summary","summary":"Fix auth bug"}`
	session2Content := `{"type":"user","message":{"content":"Help me refactor"}}`

	session1Path := filepath.Join(project1, "aaaaaaaa-1111-1111-1111-111111111111.jsonl")
	session2Path := filepath.Join(project1, "bbbbbbbb-2222-2222-2222-222222222222.jsonl")

	os.WriteFile(session1Path, []byte(session1Content), 0644)
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(session2Path, []byte(session2Content), 0644)

	sessions, err := provider.ClaudeCode{}.ScanSessions()
	if err != nil {
		t.Fatalf("ScanSessions() error = %v", err)
	}

	if len(sessions) != 2 {
		t.Fatalf("Expected 2 sessions, got %d", len(sessions))
	}

	sessionMap := make(map[string]provider.SessionInfo)
	for _, s := range sessions {
		sessionMap[s.SessionID] = s
	}

	s1 := sessionMap["aaaaaaaa-1111-1111-1111-111111111111"]
	if s1.Summary != "Fix auth bug" {
		t.Errorf("Expected Summary 'Fix auth bug', got %q", s1.Summary)
	}
	if s1.FirstUserMessage != "Fix the auth bug" {
		t.Errorf("Expected FirstUserMessage 'Fix the auth bug', got %q", s1.FirstUserMessage)
	}

	s2 := sessionMap["bbbbbbbb-2222-2222-2222-222222222222"]
	if s2.Summary != "" {
		t.Errorf("Expected empty Summary, got %q", s2.Summary)
	}
	if s2.FirstUserMessage != "Help me refactor" {
		t.Errorf("Expected FirstUserMessage 'Help me refactor', got %q", s2.FirstUserMessage)
	}
}

// scanLocalSessions keeps only sessions active after the cutoff, across every
// detected provider; a zero cutoff keeps everything.
func TestScanLocalSessions_CutoffFiltersAcrossProviders(t *testing.T) {
	seedListSessions(t) // fresh + 30-day-old Claude sessions
	seedCodexRoot(t, codexRootID)
	stubDetected(t, provider.NameClaudeCode, provider.NameCodex)

	ids := func(sessions []localSession) map[string]string {
		out := map[string]string{}
		for _, s := range sessions {
			out[s.Info.SessionID] = s.Provider
		}
		return out
	}

	recent, err := scanLocalSessions("", time.Now().Add(-5*24*time.Hour))
	if err != nil {
		t.Fatalf("scanLocalSessions: %v", err)
	}
	got := ids(recent)
	want := map[string]string{freshClaudeID: provider.NameClaudeCode, codexRootID: provider.NameCodex}
	if len(got) != len(want) {
		t.Fatalf("sessions within the cutoff = %v, want %v", got, want)
	}
	for id, p := range want {
		if got[id] != p {
			t.Errorf("session %s: provider %q, want %q (all: %v)", id, got[id], p, got)
		}
	}

	all, err := scanLocalSessions("", time.Time{})
	if err != nil {
		t.Fatalf("scanLocalSessions(zero cutoff): %v", err)
	}
	if got := ids(all); len(got) != 3 || got[oldClaudeID] != provider.NameClaudeCode {
		t.Errorf("a zero cutoff must keep every session, including the old one; got %v", got)
	}
}

// Rows with the same last activity order deterministically: provider in
// registry order, then local ID, then confab ID, whatever order they arrive in.
func TestJoinSessions_EqualActivityTieBreak(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	local := []localSession{
		{Provider: provider.NameCursor, Info: provider.SessionInfo{SessionID: "c1", ModTime: at}},
		{Provider: provider.NameCodex, Info: provider.SessionInfo{SessionID: "x2", ModTime: at}},
		localClaude(provider.SessionInfo{SessionID: "b", ModTime: at}),
		{Provider: provider.NameCodex, Info: provider.SessionInfo{SessionID: "x1", ModTime: at}},
		localClaude(provider.SessionInfo{SessionID: "a", ModTime: at}),
	}
	remote := []ownedSession{
		{ID: "r2", ExternalID: "remote-2", Provider: provider.NameOpencode, LastActivityAt: at},
		{ID: "r1", ExternalID: "remote-1", Provider: provider.NameOpencode, LastActivityAt: at},
		{ID: "newer", ExternalID: "remote-3", Provider: provider.NameCursor, LastActivityAt: at.Add(time.Second)},
	}
	type key struct{ provider, local, confab string }
	want := []key{
		{provider.NameCursor, "", "newer"}, // activity desc comes first
		{provider.NameClaudeCode, "a", ""},
		{provider.NameClaudeCode, "b", ""},
		{provider.NameCodex, "x1", ""},
		{provider.NameCodex, "x2", ""},
		{provider.NameOpencode, "", "r1"},
		{provider.NameOpencode, "", "r2"},
		{provider.NameCursor, "c1", ""},
	}
	check := func(t *testing.T, local []localSession, remote []ownedSession) {
		t.Helper()
		rows := joinSessions(local, remote)
		if len(rows) != len(want) {
			t.Fatalf("want %d rows, got %d: %+v", len(want), len(rows), rows)
		}
		for i, w := range want {
			if g := (key{rows[i].Provider, rows[i].LocalID, rows[i].ConfabID}); g != w {
				t.Errorf("row %d = %+v, want %+v", i, g, w)
			}
		}
	}
	check(t, local, remote)
	slices.Reverse(local)
	slices.Reverse(remote)
	check(t, local, remote)
}

func TestParseSince(t *testing.T) {
	tests := []struct {
		input    string
		expected time.Duration
		wantErr  bool
	}{
		{"", 0, false},
		{"2w", 2 * 7 * 24 * time.Hour, false},
		{"1w", 7 * 24 * time.Hour, false},
		{"5d", 5 * 24 * time.Hour, false},
		{"1d", 24 * time.Hour, false},
		{"12h", 12 * time.Hour, false},
		{"30m", 30 * time.Minute, false},
		{"1y", 0, true},
		{"5", 0, true},
		{"d", 0, true},
		{"w", 0, true},
		{"5x", 0, true},
		{"-1d", 0, true},
		{"1.5d", 0, true},
		{" 5d", 0, true},
		{"invalid", 0, true},
		{"0d", 0, true}, // zero would silently disable the filter
		{"15250w", 15250 * 7 * 24 * time.Hour, false},
		{"15251w", 0, true},                // overflows time.Duration
		{"99999999999999999999d", 0, true}, // overflows int64
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result, err := parseSince(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseSince(%q) must be rejected, got %v", tt.input, result)
				}
				want := "invalid --since value: " + tt.input + " (use e.g. 2w, 5d, 12h, 30m)"
				if err.Error() != want {
					t.Errorf("parseSince(%q) error = %q, want %q", tt.input, err.Error(), want)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSince(%q) unexpected error: %v", tt.input, err)
			}
			if result != tt.expected {
				t.Errorf("parseSince(%q) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

// Two backend rows for one local session (a legacy "Claude Code" row and a
// canonical one both list as claude-code) give two rows, each merging only
// that backend row with the local session.
func TestJoinSessions_TwoBackendMatchesStayIndependent(t *testing.T) {
	now := time.Now()
	titled := "Titled copy"
	local := []localSession{localClaude(provider.SessionInfo{SessionID: "s", Summary: "Local", ModTime: now.Add(-5 * time.Hour)})}
	remote := []ownedSession{
		{ID: "first", ExternalID: "s", Provider: "claude-code", Title: &titled, LastActivityAt: now.Add(-1 * time.Hour)},
		{ID: "second", ExternalID: "s", Provider: "claude-code", LastActivityAt: now.Add(-3 * time.Hour)},
	}
	rows := joinSessions(local, remote)
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %+v", rows)
	}
	second := rows[1]
	if second.ConfabID != "second" || second.LocalID != "s" {
		t.Fatalf("second row = %+v, want local s joined with backend second", second)
	}
	if second.Title != "Local" {
		t.Errorf("second row must fall back to the local title, not the other backend row's: %q", second.Title)
	}
	if !second.LastActivity.Equal(now.Add(-3 * time.Hour)) {
		t.Errorf("second row LastActivity = %v, want its own backend time", second.LastActivity)
	}
}

// TestLocalIDWidthsCoverEveryProvider pins that every registered provider has
// a LOCAL ID width (kata 87cd D3), so a new provider can't silently fall back
// to the default width and print ambiguous prefixes.
func TestLocalIDWidthsCoverEveryProvider(t *testing.T) {
	for _, name := range provider.OrderedNames() {
		if _, ok := localIDWidths[name]; !ok {
			t.Errorf("provider %q has no entry in localIDWidths", name)
		}
	}
	if len(localIDWidths) != len(provider.OrderedNames()) {
		t.Errorf("localIDWidths has %d entries for %d providers; remove stale entries", len(localIDWidths), len(provider.OrderedNames()))
	}
}

// TestShortSessionID pins list's LOCAL ID width per provider (claude-code 8,
// cursor 8, codex 12, opencode 20); a shorter ID is shown whole and carries
// no truncation marker, so it can be pasted into 'confab save'.
func TestShortSessionID(t *testing.T) {
	tests := []struct{ provider, in, want string }{
		{provider.NameClaudeCode, "aaaaaaaa-1111-1111-1111-111111111111", "aaaaaaaa"},
		{provider.NameCursor, "bbbbbbbb-2222-2222-2222-222222222222", "bbbbbbbb"},
		{provider.NameCodex, "019a1b2c-3d4e-7f00-8000-0000000000aa", "019a1b2c-3d4"},
		{provider.NameOpencode, "ses_1a2b3c4d5e6fABCDEFGHIJKLMN", "ses_1a2b3c4d5e6fABCD"},
		{"unknown", "cccccccc-3333", "cccccccc"},
		{provider.NameClaudeCode, "12345678", "12345678"},
		{provider.NameCodex, "abc", "abc"},
		{provider.NameOpencode, "", ""},
	}
	for _, tt := range tests {
		if got := shortSessionID(tt.provider, tt.in); got != tt.want {
			t.Errorf("shortSessionID(%q, %q) = %q, want %q", tt.provider, tt.in, got, tt.want)
		}
	}
	if got := shortConfabID("c0ffee00-0000-4000-8000-000000000001"); got != "c0ffee00" {
		t.Errorf("shortConfabID = %q, want the 8-char prefix", got)
	}
}

// Spec: displayID shortens an id for a progress message to its 8-rune prefix
// plus "...", and only adds "..." when it actually cut something.
func TestDisplayID(t *testing.T) {
	tests := []struct{ in, want string }{
		{"aaaaaaaa-1111-1111-1111-111111111111", "aaaaaaaa..."},
		{"123456789", "12345678..."},
		{"12345678", "12345678"},
		{"abc", "abc"},
		{"", ""},
		{"修复认证错误并添加测试", "修复认证错误并添..."},
	}
	for _, tt := range tests {
		if got := displayID(tt.in); got != tt.want {
			t.Errorf("displayID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// Spec: truncateCell prepares a string for one table cell: whitespace runs
// collapse to one space, other control characters are dropped, and the result
// keeps at most maxLen runes, ending in "..." when cut. maxLen below 4 is 4.
func TestTruncateCell(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxLen   int
		expected string
	}{
		{"short string unchanged", "Fix bug", 50, "Fix bug"},
		{"long string truncated with ellipsis", "This is a very long title that exceeds the maximum length", 30, "This is a very long title t..."},
		{"exact length unchanged", "Exactly thirty characters!!!!", 29, "Exactly thirty characters!!!!"},
		{"empty string", "", 30, ""},
		{"very small maxLen uses minimum of 4", "Hello world", 2, "H..."},
		{"counts runes not bytes so CJK under the cap is unchanged", "修复认证错误", 6, "修复认证错误"},
		{"truncates CJK on a rune boundary", "修复认证错误并添加测试", 7, "修复认证..."},
		{"never splits an emoji", "🚀🚀🚀🚀🚀🚀", 5, "🚀🚀..."},
		{"collapses newlines and runs of whitespace to single spaces", "  first line\n\nsecond\tline  ", 50, "first line second line"},
		{"collapses whitespace before measuring", "a\n\n\n\n\n\nb", 4, "a b"},
		{"drops control characters that would corrupt a table row", "red\x1b[31m alert\x07", 50, "red[31m alert"},
		{"whitespace only becomes empty", " \n\t ", 10, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := truncateCell(tt.input, tt.maxLen); got != tt.expected {
				t.Errorf("truncateCell(%q, %d) = %q, want %q", tt.input, tt.maxLen, got, tt.expected)
			}
		})
	}
}

// TestPrintListTable_ColumnsAligned asserts each column is as wide as its
// widest value (a 12-char Codex LOCAL ID widens the column past the 8-char
// header) and every row's cells start under their headers.
func TestPrintListTable_ColumnsAligned(t *testing.T) {
	now := time.Now()
	rows := []listRow{
		{Provider: "claude-code", LocalID: "aaaaaaaa-1111-1111-1111-111111111111", ConfabID: "c0ffee00-0000-4000-8000-000000000001", Title: "first", LastActivity: now},
		{Provider: "codex", LocalID: "019a1b2c-3d4e-7f00-8000-0000000000aa", Title: "修复 second", LastActivity: now},
		{Provider: "cursor", ConfabID: "deadbeef-0000-4000-8000-000000000002", LastActivity: now},
	}
	out := captureStdout(t, func() { printListTable(rows, listOptions{}) })
	lines := strings.Split(out, "\n")
	header := lines[0]
	if got := strings.Index(header, "LOCAL ID"); got != len("claude-code")+2 {
		t.Errorf("LOCAL ID header at %d, want %d (PROVIDER column as wide as claude-code):\n%s", got, len("claude-code")+2, out)
	}
	if got, want := strings.Index(header, "CONFAB ID")-strings.Index(header, "LOCAL ID"), 12+2; got != want {
		t.Errorf("LOCAL ID column width = %d, want %d (the 12-char codex prefix):\n%s", got, want, out)
	}
	want := []map[string]string{
		{"PROVIDER": "claude-code", "LOCAL ID": "aaaaaaaa", "CONFAB ID": "c0ffee00", "TITLE": "first"},
		{"PROVIDER": "codex", "LOCAL ID": "019a1b2c-3d4", "CONFAB ID": "", "TITLE": "修复 second"},
		{"PROVIDER": "cursor", "LOCAL ID": "", "CONFAB ID": "deadbeef", "TITLE": "-"},
	}
	for i, w := range want {
		row := lines[2+i]
		for col, v := range w {
			if got := tableCell(t, header, row, col); got != v {
				t.Errorf("row %d %s = %q, want %q:\n%s", i, col, got, v, out)
			}
		}
		if strings.Contains(row, "...") {
			t.Errorf("row %d IDs must not carry a truncation marker: %q", i, row)
		}
	}
	if strings.Count(lines[1], "-") < len("PROVIDER") {
		t.Errorf("second line must be the dash rule, got %q", lines[1])
	}
}

// resetListFlags undoes parsed list flags so later rootCmd tests see them
// unset (cobra keeps flag values and Changed across Execute calls).
func resetListFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		for _, name := range []string{"since", "provider", "local", "wide"} {
			f := listCmd.Flags().Lookup(name)
			if f == nil {
				continue
			}
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		}
	})
}

// runList drives the real root command and returns its exit code, stdout and
// stderr.
func runList(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	resetListFlags(t)
	setRootOutput(t, nil)
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	stdout = captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			code = run(append([]string{"list"}, args...), os.Stderr)
		})
	})
	return code, stdout, stderr
}

// seedListSessions writes a fresh and a 30-day-old Claude transcript into an
// isolated Claude dir.
func seedListSessions(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CONFAB_CONFIG_PATH", filepath.Join(home, "config.json"))
	claudeDir := filepath.Join(home, "claude")
	t.Setenv("CONFAB_CLAUDE_DIR", claudeDir)
	project := filepath.Join(claudeDir, "projects", "-tmp-demo")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(project, "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa.jsonl")
	old := filepath.Join(project, "22222222-bbbb-bbbb-bbbb-bbbbbbbbbbbb.jsonl")
	for _, p := range []string{fresh, old} {
		if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"hello"}}`+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(old, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
}

// `confab list -s 5d` keeps only sessions active in the last 5 days, and the
// footer's save hint names --provider (save requires it, kata m9mb).
func TestListCmd_SinceFiltersAndHintNamesProvider(t *testing.T) {
	seedListSessions(t)

	code, stdout, stderr := runList(t, "--provider", "claude-code", "-s", "5d")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "11111111") {
		t.Errorf("fresh session must be listed:\n%s", stdout)
	}
	if strings.Contains(stdout, "22222222") {
		t.Errorf("30-day-old session must be filtered out by -s 5d:\n%s", stdout)
	}
	if !strings.Contains(stdout, "Use 'confab save --provider claude-code <local-id>' to upload.") {
		t.Errorf("footer must name --provider claude-code:\n%s", stdout)
	}
}

// `--since 5w` (the long form, with the week unit) reaches back far enough to
// include the 30-day-old session.
func TestListCmd_SinceLongFormWeeks(t *testing.T) {
	seedListSessions(t)

	code, stdout, stderr := runList(t, "--provider", "claude-code", "--since", "5w")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	for _, id := range []string{"11111111", "22222222"} {
		if !strings.Contains(stdout, id) {
			t.Errorf("session %s must be listed with --since 5w:\n%s", id, stdout)
		}
	}
}

// With nothing in range, list names the --since window it used.
func TestListCmd_SinceNoMatches(t *testing.T) {
	seedListSessions(t)
	twoHoursAgo := time.Now().Add(-2 * time.Hour)
	claudeDir := os.Getenv("CONFAB_CLAUDE_DIR")
	if err := os.Chtimes(filepath.Join(claudeDir, "projects", "-tmp-demo", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa.jsonl"), twoHoursAgo, twoHoursAgo); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runList(t, "--provider", "claude-code", "-s", "30m")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "No sessions found within the last 30m") {
		t.Errorf("want the empty-window message, got:\n%s", stdout)
	}
}

// An invalid --since value fails with one spec-worded error line.
func TestListCmd_SinceInvalidValue(t *testing.T) {
	seedListSessions(t)

	code, _, stderr := runList(t, "--provider", "claude-code", "-s", "1y")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	want := "Error: invalid --since value: 1y (use e.g. 2w, 5d, 12h, 30m)"
	if got := errorLines(stderr); len(got) != 1 || got[0] != want {
		t.Errorf("Error: lines = %q, want [%q]", got, want)
	}
}

// --duration/-d is removed outright (hard rename to --since), not aliased.
func TestListCmd_DurationFlagRemoved(t *testing.T) {
	seedListSessions(t)

	for _, args := range [][]string{
		{"--provider", "claude-code", "--duration", "5d"},
		{"--provider", "claude-code", "-d", "5d"},
	} {
		code, _, stderr := runList(t, args...)
		if code != 1 {
			t.Errorf("%v: exit code = %d, want 1", args, code)
		}
		lines := errorLines(stderr)
		if len(lines) != 1 || !strings.Contains(lines[0], "unknown") {
			t.Errorf("%v: want one unknown-flag error, got %q", args, lines)
		}
	}
	if f := listCmd.Flags().Lookup("since"); f == nil || f.Shorthand != "s" {
		t.Errorf("list must define --since with shorthand -s, got %+v", f)
	}
}
