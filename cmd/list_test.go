package cmd

import (
	"os"
	"path/filepath"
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

func TestFormatSessionRow(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name      string
		session   provider.SessionInfo
		wantID    string
		wantTitle string
	}{
		{
			name: "session with summary",
			session: provider.SessionInfo{
				SessionID: "aaaaaaaa-1111-1111-1111-111111111111",
				Summary:   "Fix authentication bug",
				ModTime:   now.Add(-2 * time.Hour),
			},
			wantID:    "aaaaaaaa",
			wantTitle: "Fix authentication bug",
		},
		{
			name: "session with first user message only",
			session: provider.SessionInfo{
				SessionID:        "bbbbbbbb-2222-2222-2222-222222222222",
				FirstUserMessage: "Help me refactor",
				ModTime:          now.Add(-1 * time.Hour),
			},
			wantID:    "bbbbbbbb",
			wantTitle: "Help me refactor",
		},
		{
			name: "session with both - summary takes precedence",
			session: provider.SessionInfo{
				SessionID:        "cccccccc-3333-3333-3333-333333333333",
				Summary:          "The summary",
				FirstUserMessage: "The user message",
				ModTime:          now.Add(-30 * time.Minute),
			},
			wantID:    "cccccccc",
			wantTitle: "The summary",
		},
		{
			name: "session without title",
			session: provider.SessionInfo{
				SessionID: "dddddddd-4444-4444-4444-444444444444",
				ModTime:   now.Add(-1 * time.Hour),
			},
			wantID:    "dddddddd",
			wantTitle: "-",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, title, activity := formatSessionRow(tt.session)

			if id != tt.wantID {
				t.Errorf("ID column must be the bare 8-char prefix %q (no \"...\"), got %q", tt.wantID, id)
			}
			if title != tt.wantTitle {
				t.Errorf("Expected title %q, got %q", tt.wantTitle, title)
			}
			if activity == "" {
				t.Error("Expected activity to be non-empty")
			}
		})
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

func TestListSessions_FilterBySince(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("CONFAB_CLAUDE_DIR", tmpDir)

	projectsDir := filepath.Join(tmpDir, "projects")
	project := filepath.Join(projectsDir, "test-project")
	os.MkdirAll(project, 0755)

	recentSession := filepath.Join(project, "aaaaaaaa-1111-1111-1111-111111111111.jsonl")
	if err := os.WriteFile(recentSession, []byte(`{"type":"summary","summary":"Recent session"}`), 0644); err != nil {
		t.Fatalf("write recent session: %v", err)
	}

	// Plant an old session that must be filtered OUT. Without this,
	// the test would pass even if scanAndFilterSessions returned every
	// session regardless of --since — the assertion `len == 1` would
	// be satisfied by the recent-only setup.
	oldSession := filepath.Join(project, "bbbbbbbb-2222-2222-2222-222222222222.jsonl")
	if err := os.WriteFile(oldSession, []byte(`{"type":"summary","summary":"Old session"}`), 0644); err != nil {
		t.Fatalf("write old session: %v", err)
	}
	oldTime := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(oldSession, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes old session: %v", err)
	}

	filtered, err := scanAndFilterSessions(provider.ClaudeCode{}, "1h")
	if err != nil {
		t.Fatalf("scanAndFilterSessions error: %v", err)
	}
	if len(filtered) != 1 {
		t.Fatalf("Expected 1 session within last hour, got %d", len(filtered))
	}
	if got := filtered[0].SessionID; got != "aaaaaaaa-1111-1111-1111-111111111111" {
		t.Errorf("expected recent session retained, got %q", got)
	}

	// Sanity-check the inverse: with no filter, both should appear.
	all, err := scanAndFilterSessions(provider.ClaudeCode{}, "")
	if err != nil {
		t.Fatalf("scanAndFilterSessions(unfiltered) error: %v", err)
	}
	if len(all) != 2 {
		t.Errorf("Expected 2 sessions without filter, got %d", len(all))
	}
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

// TestShortSessionID pins the list ID column: an 8-char prefix that can be
// pasted straight into 'confab save', or the whole ID when it is shorter.
func TestShortSessionID(t *testing.T) {
	tests := []struct{ in, want string }{
		{"aaaaaaaa-1111-1111-1111-111111111111", "aaaaaaaa"},
		{"12345678", "12345678"},
		{"123456789", "12345678"},
		{"abc", "abc"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := shortSessionID(tt.in); got != tt.want {
			t.Errorf("shortSessionID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestPrintSessionTable_IDColumnAligned asserts every row's ID fills exactly
// the 8-wide column under the "ID" header, so the TITLE column lines up.
func TestPrintSessionTable_IDColumnAligned(t *testing.T) {
	sessions := []provider.SessionInfo{
		{SessionID: "aaaaaaaa-1111-1111-1111-111111111111", Summary: "first", ModTime: time.Now()},
		{SessionID: "bbbbbbbb-2222-2222-2222-222222222222", Summary: "second", ModTime: time.Now()},
	}
	out := captureStdout(t, func() { printSessionTable(provider.ClaudeCode{}, sessions) })
	lines := strings.Split(out, "\n")
	titleCol := strings.Index(lines[0], "TITLE")
	if titleCol != 10 {
		t.Fatalf("header TITLE column = %d, want 10:\n%s", titleCol, out)
	}
	rows := []struct{ id, title string }{
		{"aaaaaaaa", "first"},
		{"bbbbbbbb", "second"},
	}
	for i, want := range rows {
		row := lines[2+i]
		if !strings.HasPrefix(row, want.id+"  ") {
			t.Errorf("row %d = %q, want ID %q followed by the column gap", i, row, want.id)
		}
		if strings.Contains(row, "...") {
			t.Errorf("row %d must not carry a truncation marker: %q", i, row)
		}
		if got := strings.Index(row, want.title); got != titleCol {
			t.Errorf("row %d title starts at %d, want %d (aligned with header)", i, got, titleCol)
		}
	}
}

// resetListFlags undoes parsed list flags so later rootCmd tests see them
// unset (cobra keeps flag values and Changed across Execute calls).
func resetListFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		for _, name := range []string{"since", "provider"} {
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
	if !strings.Contains(stdout, "11111111  ") {
		t.Errorf("fresh session must be listed:\n%s", stdout)
	}
	if strings.Contains(stdout, "22222222") {
		t.Errorf("30-day-old session must be filtered out by -s 5d:\n%s", stdout)
	}
	if !strings.Contains(stdout, "Use 'confab save --provider claude-code <id>' to upload.") {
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
