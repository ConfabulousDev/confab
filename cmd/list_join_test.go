package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/codextest"
	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// fakeSession is one row the fake backend serves from GET /api/v1/sessions/owned.
type fakeSession struct {
	ID, ExternalID, Provider string
	Title                    *string // nil is served as JSON null
	LastActivity             time.Time
}

// fakeListBackend serves the e6e0 contract: the public capabilities probe
// and the API-key owned-sessions listing (provider csv + inclusive since
// filters, keyset-style cursor paging, 400 on a bad limit).
type fakeListBackend struct {
	capsStatus  int  // 0 → 200
	sessionList bool // the session_list capability flag
	ownedStatus int  // 0 → 200
	pageSize    int  // 0 → honor the request's limit
	sessions    []fakeSession

	mu         sync.Mutex
	capsCalls  int
	ownedCalls []url.Values
}

func (f *fakeListBackend) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/capabilities":
			f.capsCalls++
			if f.capsStatus != 0 {
				http.Error(w, "nope", f.capsStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]bool{"workflow_files": true, "session_list": f.sessionList})
		case "/api/v1/sessions/owned":
			q := r.URL.Query()
			f.ownedCalls = append(f.ownedCalls, q)
			if r.Header.Get("Authorization") != "Bearer test-key" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if f.ownedStatus != 0 {
				http.Error(w, `{"error":"Unauthorized"}`, f.ownedStatus)
				return
			}
			f.serveOwned(t, w, q)
		default:
			http.NotFound(w, r)
		}
	})
}

func (f *fakeListBackend) serveOwned(t *testing.T, w http.ResponseWriter, q url.Values) {
	limit, err := strconv.Atoi(q.Get("limit"))
	if q.Get("limit") != "" && (err != nil || limit < 1 || limit > 500) {
		http.Error(w, "limit must be an integer between 1 and 500", http.StatusBadRequest)
		return
	}
	if limit == 0 {
		limit = 200
	}
	if f.pageSize != 0 {
		limit = f.pageSize
	}
	var since time.Time
	if v := q.Get("since"); v != "" {
		since, err = time.Parse(time.RFC3339, v)
		if err != nil {
			http.Error(w, "since must be an RFC3339 timestamp", http.StatusBadRequest)
			return
		}
	}
	providers := map[string]bool{}
	for _, p := range strings.Split(q.Get("provider"), ",") {
		if p != "" {
			providers[strings.ToLower(p)] = true
		}
	}

	var rows []fakeSession
	for _, s := range f.sessions {
		if len(providers) > 0 && !providers[s.Provider] {
			continue
		}
		if !since.IsZero() && s.LastActivity.Before(since) {
			continue
		}
		rows = append(rows, s)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].LastActivity.After(rows[j].LastActivity) })

	start := 0
	if c := q.Get("cursor"); c != "" {
		start, err = strconv.Atoi(strings.TrimPrefix(c, "cur-"))
		if err != nil {
			http.Error(w, "Invalid cursor", http.StatusBadRequest)
			return
		}
	}
	end := min(start+limit, len(rows))
	page := make([]map[string]any, 0, end-start)
	for _, s := range rows[start:end] {
		var title any
		if s.Title != nil {
			title = *s.Title
		}
		page = append(page, map[string]any{
			"id": s.ID, "external_id": s.ExternalID, "provider": s.Provider,
			"title": title, "last_activity_at": s.LastActivity.UTC().Format(time.RFC3339),
		})
	}
	resp := map[string]any{"sessions": page, "has_more": end < len(rows)}
	if end < len(rows) {
		resp["next_cursor"] = "cur-" + strconv.Itoa(end)
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		t.Errorf("encode owned response: %v", err)
	}
}

func (f *fakeListBackend) calls() (caps int, owned []url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.capsCalls, append([]url.Values(nil), f.ownedCalls...)
}

// startListBackend starts f and writes an authenticated default config
// pointing at it (call after seedListSessions, which sets CONFAB_CONFIG_PATH).
func startListBackend(t *testing.T, f *fakeListBackend) {
	t.Helper()
	startListBackendHandler(t, f.handler(t))
}

// startListBackendHandler starts h and writes an authenticated default config
// pointing at it.
func startListBackendHandler(t *testing.T, h http.Handler) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	writeConfigFile(t, os.Getenv("CONFAB_CONFIG_PATH"), config.UploadConfig{BackendURL: srv.URL, APIKey: "test-key"})
}

// stubDetected makes provider.DetectInstalled report exactly names.
func stubDetected(t *testing.T, names ...string) {
	t.Helper()
	origLook, origState := provider.LookPath, provider.StateDirPresent
	t.Cleanup(func() { provider.LookPath, provider.StateDirPresent = origLook, origState })
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	provider.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
	provider.StateDirPresent = func(p provider.Provider) bool { return want[p.Name()] }
}

func strPtr(s string) *string { return &s }

// tableCell returns row's value in the column headed col: the text from that
// header's start to the next header's start, trimmed. Positions are in runes,
// matching list's rune-based padding.
func tableCell(t *testing.T, header, row, col string) string {
	t.Helper()
	cols := []string{"PROVIDER", "LOCAL ID", "CONFAB ID", "TITLE", "LAST ACTIVITY"}
	runeIndex := func(s, sub string) int {
		i := strings.Index(s, sub)
		if i < 0 {
			return -1
		}
		return len([]rune(s[:i]))
	}
	start := runeIndex(header, col)
	if start < 0 {
		t.Fatalf("header %q has no %s column", header, col)
	}
	r := []rune(row)
	end := len(r)
	for _, c := range cols {
		if i := runeIndex(header, c); i > start && i < end {
			end = i
		}
	}
	if start >= len(r) {
		return ""
	}
	return strings.TrimSpace(string(r[start:min(end, len(r))]))
}

// tableRows splits list output into its header and data rows (skipping the
// dash rule and everything from the blank line before the footer).
func tableRows(t *testing.T, stdout string) (header string, rows []string) {
	t.Helper()
	lines := strings.Split(stdout, "\n")
	if len(lines) < 2 {
		t.Fatalf("no table in output:\n%s", stdout)
	}
	for _, l := range lines[2:] {
		if l == "" {
			break
		}
		rows = append(rows, l)
	}
	return lines[0], rows
}

// rowFor returns the first data row whose cell in col equals want.
func rowFor(t *testing.T, header string, rows []string, col, want string) string {
	t.Helper()
	for _, r := range rows {
		if tableCell(t, header, r, col) == want {
			return r
		}
	}
	t.Fatalf("no row with %s = %q in:\n%s\n%s", col, want, header, strings.Join(rows, "\n"))
	return ""
}

const (
	freshClaudeID = "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	oldClaudeID   = "22222222-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
)

// Default mode is the outer join of local and backend sessions: matched rows
// carry both IDs, local-only rows leave CONFAB ID blank, backend-only rows
// (from other machines) leave LOCAL ID blank, sorted by last activity.
func TestListCmd_JoinedOuterJoinColumns(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode)
	f := &fakeListBackend{sessionList: true, sessions: []fakeSession{
		{ID: "c0ffee00-0000-4000-8000-000000000001", ExternalID: freshClaudeID, Provider: "claude-code",
			Title: strPtr("Backend title"), LastActivity: time.Now().Add(-3 * time.Hour)},
		{ID: "deadbeef-0000-4000-8000-000000000002", ExternalID: "33333333-cccc-cccc-cccc-cccccccccccc", Provider: "claude-code",
			LastActivity: time.Now().Add(-48 * time.Hour)},
	}}
	startListBackend(t, f)

	code, stdout, stderr := runList(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if stderr != "" {
		t.Errorf("a working backend must print no notice, got stderr:\n%s", stderr)
	}
	header, rows := tableRows(t, stdout)
	for _, col := range []string{"PROVIDER", "LOCAL ID", "CONFAB ID", "TITLE", "LAST ACTIVITY"} {
		if !strings.Contains(header, col) {
			t.Errorf("joined header must have %s column: %q", col, header)
		}
	}
	if !(strings.Index(header, "PROVIDER") < strings.Index(header, "LOCAL ID") &&
		strings.Index(header, "LOCAL ID") < strings.Index(header, "CONFAB ID") &&
		strings.Index(header, "CONFAB ID") < strings.Index(header, "TITLE") &&
		strings.Index(header, "TITLE") < strings.Index(header, "LAST ACTIVITY")) {
		t.Errorf("columns must be PROVIDER | LOCAL ID | CONFAB ID | TITLE | LAST ACTIVITY: %q", header)
	}
	if len(rows) != 3 {
		t.Fatalf("want 3 rows (matched, backend-only, local-only), got %d:\n%s", len(rows), stdout)
	}

	matched := rows[0]
	if got := tableCell(t, header, matched, "LOCAL ID"); got != "11111111" {
		t.Errorf("first row (most recent) must be the matched local session, LOCAL ID = %q:\n%s", got, stdout)
	}
	if got := tableCell(t, header, matched, "CONFAB ID"); got != "c0ffee00" {
		t.Errorf("matched row CONFAB ID = %q, want the 8-char backend prefix c0ffee00", got)
	}
	if got := tableCell(t, header, matched, "TITLE"); got != "Backend title" {
		t.Errorf("matched row must prefer the backend title, got %q", got)
	}
	if got := tableCell(t, header, matched, "PROVIDER"); got != "claude-code" {
		t.Errorf("PROVIDER = %q, want claude-code", got)
	}

	remote := rows[1]
	if got := tableCell(t, header, remote, "LOCAL ID"); got != "" {
		t.Errorf("backend-only row must leave LOCAL ID blank, got %q", got)
	}
	if got := tableCell(t, header, remote, "CONFAB ID"); got != "deadbeef" {
		t.Errorf("backend-only row CONFAB ID = %q, want deadbeef", got)
	}
	if got := tableCell(t, header, remote, "TITLE"); got != "-" {
		t.Errorf("a null backend title with no local copy shows '-', got %q", got)
	}
	if got := tableCell(t, header, remote, "LAST ACTIVITY"); got != "2d ago" {
		t.Errorf("backend-only LAST ACTIVITY = %q, want 2d ago", got)
	}

	local := rows[2]
	if got := tableCell(t, header, local, "LOCAL ID"); got != "22222222" {
		t.Errorf("oldest row must be the local-only session, got LOCAL ID %q", got)
	}
	if got := tableCell(t, header, local, "CONFAB ID"); got != "" {
		t.Errorf("local-only row must leave CONFAB ID blank, got %q", got)
	}

	if !strings.Contains(stdout, "3 session(s) found. Use 'confab save --provider <name> <local-id>' to upload.") {
		t.Errorf("without --provider the save hint is generic:\n%s", stdout)
	}

	_, owned := f.calls()
	if len(owned) != 1 {
		t.Fatalf("want one owned-sessions request, got %d", len(owned))
	}
	if q := owned[0]; q.Get("provider") != "" || q.Get("since") != "" || q.Get("limit") != "500" {
		t.Errorf("without --provider/--since the backend query is unfiltered at the max page size, got %v", q)
	}
}

// A matched row's LAST ACTIVITY is the later of the local and backend times,
// and the sort uses that time.
func TestListCmd_JoinedLastActivityIsLaterOfBoth(t *testing.T) {
	seedListSessions(t) // 22222222 is 30 days old locally
	stubDetected(t, provider.NameClaudeCode)
	startListBackend(t, &fakeListBackend{sessionList: true, sessions: []fakeSession{
		{ID: "abcdef01-0000-4000-8000-000000000001", ExternalID: oldClaudeID, Provider: "claude-code",
			LastActivity: time.Now().Add(-2 * time.Hour)},
	}})

	code, stdout, stderr := runList(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	header, rows := tableRows(t, stdout)
	row := rowFor(t, header, rows, "LOCAL ID", "22222222")
	if got := tableCell(t, header, row, "LAST ACTIVITY"); got != "2h ago" {
		t.Errorf("LAST ACTIVITY must be the later backend time, got %q", got)
	}
	if got := tableCell(t, header, row, "TITLE"); got != "hello" {
		t.Errorf("a null backend title falls back to the local first message, got %q", got)
	}
	if tableCell(t, header, rows[0], "LOCAL ID") != "11111111" || tableCell(t, header, rows[1], "LOCAL ID") != "22222222" {
		t.Errorf("rows must sort by the joined last activity:\n%s", stdout)
	}
}

// --local is today's behaviour: local sessions only, LOCAL ID header,
// PROVIDER column, and the backend is never contacted.
func TestListCmd_LocalNeverCallsBackend(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode)
	f := &fakeListBackend{sessionList: true, sessions: []fakeSession{
		{ID: "deadbeef-0000-4000-8000-000000000002", ExternalID: "33333333", Provider: "claude-code", LastActivity: time.Now()},
	}}
	startListBackend(t, f)

	code, stdout, stderr := runList(t, "--local")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if caps, owned := f.calls(); caps != 0 || len(owned) != 0 {
		t.Errorf("--local must never call the backend (caps=%d owned=%d)", caps, len(owned))
	}
	header, rows := tableRows(t, stdout)
	if !strings.HasPrefix(header, "PROVIDER") || !strings.Contains(header, "LOCAL ID") {
		t.Errorf("--local header must be PROVIDER | LOCAL ID | ...: %q", header)
	}
	if strings.Contains(header, "CONFAB ID") {
		t.Errorf("--local must not show a CONFAB ID column: %q", header)
	}
	if len(rows) != 2 || strings.Contains(stdout, "deadbeef") {
		t.Errorf("--local lists only the 2 local sessions:\n%s", stdout)
	}
	if stderr != "" {
		t.Errorf("--local prints no backend notice, got:\n%s", stderr)
	}
}

// An unusable backend degrades to local rows plus one stderr notice, exit 0.
func TestListCmd_BackendUnavailableFallsBackToLocal(t *testing.T) {
	tests := []struct {
		name       string
		backend    *fakeListBackend // nil → no config (not logged in)
		wantReason string
		wantOwned  bool
	}{
		{"capabilities endpoint missing (404)", &fakeListBackend{capsStatus: http.StatusNotFound}, "does not support session listing", false},
		{"session_list capability false", &fakeListBackend{sessionList: false}, "does not support session listing", false},
		{"owned list returns 401", &fakeListBackend{sessionList: true, ownedStatus: http.StatusUnauthorized}, "unauthorized", true},
		{"owned list returns 500", &fakeListBackend{sessionList: true, ownedStatus: http.StatusInternalServerError}, "500", true},
		{"not logged in", nil, "not authenticated", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seedListSessions(t)
			stubDetected(t, provider.NameClaudeCode)
			if tt.backend != nil {
				startListBackend(t, tt.backend)
			}

			code, stdout, stderr := runList(t)
			if code != 0 {
				t.Fatalf("an unusable backend must not fail list; exit code = %d, stderr:\n%s", code, stderr)
			}
			lines := strings.Split(strings.TrimSpace(stderr), "\n")
			if len(lines) != 1 || !strings.HasPrefix(lines[0], "backend sessions unavailable (") ||
				!strings.HasSuffix(lines[0], "); showing local only") || !strings.Contains(lines[0], tt.wantReason) {
				t.Errorf("want one notice line naming %q, got stderr:\n%s", tt.wantReason, stderr)
			}
			header, rows := tableRows(t, stdout)
			if !strings.Contains(header, "CONFAB ID") {
				t.Errorf("joined mode keeps the CONFAB ID column (blank) on fallback: %q", header)
			}
			if len(rows) != 2 {
				t.Fatalf("both local sessions must still be listed:\n%s", stdout)
			}
			for _, r := range rows {
				if got := tableCell(t, header, r, "CONFAB ID"); got != "" {
					t.Errorf("CONFAB ID must be blank on fallback, got %q", got)
				}
			}
			if tt.backend != nil {
				if _, owned := tt.backend.calls(); (len(owned) > 0) != tt.wantOwned {
					t.Errorf("owned-sessions called = %v, want %v (the capability gates the call)", len(owned) > 0, tt.wantOwned)
				}
			}
		})
	}
}

// Every backend page is followed via next_cursor until has_more is false.
func TestListCmd_FollowsBackendPagination(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode)
	var sessions []fakeSession
	for i := range 5 {
		sessions = append(sessions, fakeSession{
			ID:         "0000000" + strconv.Itoa(i) + "-0000-4000-8000-000000000000",
			ExternalID: "remote-" + strconv.Itoa(i), Provider: "codex",
			LastActivity: time.Now().Add(-time.Duration(i+1) * 24 * time.Hour),
		})
	}
	f := &fakeListBackend{sessionList: true, pageSize: 2, sessions: sessions}
	startListBackend(t, f)

	code, stdout, stderr := runList(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	header, rows := tableRows(t, stdout)
	for i := range 5 {
		rowFor(t, header, rows, "CONFAB ID", "0000000"+strconv.Itoa(i))
	}
	_, owned := f.calls()
	if len(owned) != 3 {
		t.Fatalf("5 rows at 2 per page need 3 requests, got %d", len(owned))
	}
	if owned[0].Get("cursor") != "" || owned[1].Get("cursor") != "cur-2" || owned[2].Get("cursor") != "cur-4" {
		t.Errorf("each request must send the previous next_cursor, got %v", owned)
	}
}

// A backend that claims more pages but sends no cursor (or the same cursor
// again) is treated as unusable rather than looped on forever.
func TestListCmd_BrokenPaginationFallsBack(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
	}{
		{"has_more without next_cursor", `{"sessions":[],"has_more":true}`},
		{"repeated cursor", `{"sessions":[],"has_more":true,"next_cursor":"same"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			seedListSessions(t)
			stubDetected(t, provider.NameClaudeCode)
			calls := 0
			startListBackendHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/capabilities" {
					_, _ = w.Write([]byte(`{"session_list":true}`))
					return
				}
				calls++
				if calls > 10 {
					t.Errorf("list kept paging a broken cursor")
					http.Error(w, "stop", http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte(tt.body))
			}))

			code, stdout, stderr := runList(t)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if !strings.Contains(stderr, "backend sessions unavailable (") {
				t.Errorf("want the fallback notice, got stderr:\n%s", stderr)
			}
			if _, rows := tableRows(t, stdout); len(rows) != 2 {
				t.Errorf("local rows must still be listed:\n%s", stdout)
			}
		})
	}
}

// seedCodexRoot adds one Codex root session to a fresh codextest fixture.
func seedCodexRoot(t *testing.T, uuid string) {
	t.Helper()
	fx := codextest.NewFixture(t)
	fx.AddRoot(uuid).WithSessionMeta("/tmp/demo").WithUserMessage("codex task")
}

const codexRootID = "019a1b2c-3d4e-7f00-8000-0000000000aa"

// --provider codex scopes both sides: only Codex local sessions are scanned,
// the backend query carries provider=codex, and the Codex LOCAL ID is the
// 12-char prefix.
func TestListCmd_ProviderScopesBothSides(t *testing.T) {
	seedListSessions(t)
	seedCodexRoot(t, codexRootID)
	f := &fakeListBackend{sessionList: true, sessions: []fakeSession{
		{ID: "c0dec0de-0000-4000-8000-000000000001", ExternalID: codexRootID, Provider: "codex",
			Title: strPtr("Codex backend title"), LastActivity: time.Now().Add(-time.Hour)},
		{ID: "c1aude00-0000-4000-8000-000000000002", ExternalID: freshClaudeID, Provider: "claude-code",
			LastActivity: time.Now().Add(-time.Hour)},
	}}
	startListBackend(t, f)

	code, stdout, stderr := runList(t, "--provider", "codex")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	header, rows := tableRows(t, stdout)
	if len(rows) != 1 {
		t.Fatalf("--provider codex lists only the Codex session:\n%s", stdout)
	}
	if got := tableCell(t, header, rows[0], "LOCAL ID"); got != "019a1b2c-3d4" {
		t.Errorf("Codex LOCAL ID must be the 12-char prefix, got %q", got)
	}
	if got := tableCell(t, header, rows[0], "CONFAB ID"); got != "c0dec0de" {
		t.Errorf("Codex row must join on its root thread UUID, CONFAB ID = %q", got)
	}
	if got := tableCell(t, header, rows[0], "PROVIDER"); got != "codex" {
		t.Errorf("PROVIDER = %q, want codex", got)
	}
	if !strings.Contains(stdout, "Use 'confab save --provider codex <local-id>' to upload.") {
		t.Errorf("with --provider the save hint names it:\n%s", stdout)
	}
	if _, owned := f.calls(); len(owned) != 1 || owned[0].Get("provider") != "codex" {
		t.Errorf("backend query must carry provider=codex, got %v", owned)
	}
}

// The same external_id under a different provider is not a match: the join
// key is (provider, external_id).
func TestListCmd_JoinKeyIncludesProvider(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode)
	startListBackend(t, &fakeListBackend{sessionList: true, sessions: []fakeSession{
		{ID: "0dd00000-0000-4000-8000-000000000001", ExternalID: freshClaudeID, Provider: "cursor", LastActivity: time.Now()},
	}})

	code, stdout, stderr := runList(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	header, rows := tableRows(t, stdout)
	if len(rows) != 3 {
		t.Fatalf("a cross-provider external_id must stay a separate row, got:\n%s", stdout)
	}
	if got := tableCell(t, header, rowFor(t, header, rows, "LOCAL ID", "11111111"), "CONFAB ID"); got != "" {
		t.Errorf("claude-code session must not join a cursor backend row, got CONFAB ID %q", got)
	}
	if got := tableCell(t, header, rowFor(t, header, rows, "CONFAB ID", "0dd00000"), "PROVIDER"); got != "cursor" {
		t.Errorf("backend-only row keeps its own provider, got %q", got)
	}
}

// --since applies to both sides: local rows filter on ModTime and the backend
// gets an RFC3339 since of now-window. The join is approximate: a recently
// active local session whose backend copy is older than the window shows a
// blank CONFAB ID.
func TestListCmd_SinceAppliesToBothSidesApproximately(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode)
	f := &fakeListBackend{sessionList: true, sessions: []fakeSession{
		// The backend's copy of the fresh local session is stale (10d).
		{ID: "57a1e000-0000-4000-8000-000000000001", ExternalID: freshClaudeID, Provider: "claude-code",
			LastActivity: time.Now().Add(-10 * 24 * time.Hour)},
		{ID: "4ecent00-0000-4000-8000-000000000002", ExternalID: "remote-recent", Provider: "codex",
			LastActivity: time.Now().Add(-24 * time.Hour)},
	}}
	startListBackend(t, f)

	before := time.Now()
	code, stdout, stderr := runList(t, "-s", "5d")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	_, owned := f.calls()
	if len(owned) != 1 {
		t.Fatalf("want one owned request, got %d", len(owned))
	}
	since, err := time.Parse(time.RFC3339, owned[0].Get("since"))
	if err != nil {
		t.Fatalf("since must be RFC3339, got %q", owned[0].Get("since"))
	}
	if want := before.Add(-5 * 24 * time.Hour); since.Before(want.Add(-2*time.Second)) || since.After(time.Now().Add(-5*24*time.Hour).Add(time.Second)) {
		t.Errorf("since = %v, want ~now-5d (%v)", since, want)
	}

	header, rows := tableRows(t, stdout)
	if len(rows) != 2 {
		t.Fatalf("want the fresh local row and the recent backend row:\n%s", stdout)
	}
	if strings.Contains(stdout, "22222222") {
		t.Errorf("the 30-day-old local session is outside -s 5d:\n%s", stdout)
	}
	if got := tableCell(t, header, rowFor(t, header, rows, "LOCAL ID", "11111111"), "CONFAB ID"); got != "" {
		t.Errorf("approximate join: a backend copy older than the window is not fetched, so CONFAB ID is blank; got %q", got)
	}
	rowFor(t, header, rows, "CONFAB ID", "4ecent00")
}

// --wide shows both IDs in full and widens the title cap to 120.
func TestListCmd_WideShowsFullIDs(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode)
	long := strings.Repeat("x", 200)
	startListBackend(t, &fakeListBackend{sessionList: true, sessions: []fakeSession{
		{ID: "c0ffee00-0000-4000-8000-000000000001", ExternalID: freshClaudeID, Provider: "claude-code",
			Title: strPtr(long), LastActivity: time.Now()},
	}})

	code, stdout, stderr := runList(t, "--wide")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	header, rows := tableRows(t, stdout)
	row := rowFor(t, header, rows, "LOCAL ID", freshClaudeID)
	if got := tableCell(t, header, row, "CONFAB ID"); got != "c0ffee00-0000-4000-8000-000000000001" {
		t.Errorf("--wide CONFAB ID must be the full ID, got %q", got)
	}
	if got := tableCell(t, header, row, "TITLE"); got != strings.Repeat("x", 117)+"..." {
		t.Errorf("--wide title cap is 120 runes, got %d runes", len([]rune(got)))
	}

	// Default mode caps the same title at 50 (cobra keeps flag values across
	// runs in one test, so turn --wide off explicitly).
	code, stdout, _ = runList(t, "--wide=false")
	if code != 0 {
		t.Fatal("default run failed")
	}
	header, rows = tableRows(t, stdout)
	if got := tableCell(t, header, rowFor(t, header, rows, "LOCAL ID", "11111111"), "TITLE"); got != strings.Repeat("x", 47)+"..." {
		t.Errorf("default title cap is 50 runes, got %q", got)
	}
}

// Without --provider, list scans every detected provider; one whose scan
// fails (OpenCode with no DB) is skipped with a single warning and the rest
// still list.
func TestListCmd_NoProviderSkipsFailingScan(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode, provider.NameOpencode)
	t.Setenv("CONFAB_OPENCODE_DB", filepath.Join(t.TempDir(), "missing", "opencode.db"))

	code, stdout, stderr := runList(t, "--local")
	if code != 0 {
		t.Fatalf("a failing detected provider must not fail list; exit code = %d, stderr:\n%s", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "warning: skipping opencode: ") {
		t.Errorf("want one 'warning: skipping opencode: <err>' line, got:\n%s", stderr)
	}
	if _, rows := tableRows(t, stdout); len(rows) != 2 {
		t.Errorf("Claude sessions must still be listed:\n%s", stdout)
	}
}

// An invalid --since fails before any provider is scanned, so a failing
// detected provider prints no warning first.
func TestListCmd_InvalidSinceFailsBeforeScanning(t *testing.T) {
	seedListSessions(t)
	stubDetected(t, provider.NameClaudeCode, provider.NameOpencode)
	t.Setenv("CONFAB_OPENCODE_DB", filepath.Join(t.TempDir(), "missing", "opencode.db"))

	code, stdout, stderr := runList(t, "--local", "-s", "0d")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if strings.Contains(stderr, "warning: skipping") {
		t.Errorf("an invalid --since must fail before scanning, got a scan warning:\n%s", stderr)
	}
	if lines := errorLines(stderr); len(lines) != 1 || !strings.HasPrefix(lines[0], "Error: invalid --since value: 0d") {
		t.Errorf("want one invalid --since error line, got %q", lines)
	}
	if stdout != "" {
		t.Errorf("want no table output, got:\n%s", stdout)
	}
}

// An explicitly named --provider whose scan fails keeps the hard error.
func TestListCmd_NamedProviderScanErrorFails(t *testing.T) {
	seedListSessions(t)
	t.Setenv("CONFAB_OPENCODE_DB", filepath.Join(t.TempDir(), "missing", "opencode.db"))

	code, _, stderr := runList(t, "--local", "--provider", "opencode")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if lines := errorLines(stderr); len(lines) != 1 || !strings.Contains(lines[0], "failed to scan sessions") {
		t.Errorf("want one scan error line, got %q", lines)
	}
}

// With no providers detected and nothing on the backend, list says so.
func TestListCmd_NothingFound(t *testing.T) {
	seedListSessions(t)
	stubDetected(t)

	code, stdout, stderr := runList(t, "--local")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if strings.TrimSpace(stdout) != "No sessions found" {
		t.Errorf("want 'No sessions found', got:\n%s", stdout)
	}
}
