package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/opencodetest"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/sync"
)

// startOpenCodeDaemon runs an OpenCode daemon for externalID and returns a
// function that cancels it and waits for it to exit. Callers wait on what the
// daemon did (waitFor) before stopping it, never a fixed sleep.
func startOpenCodeDaemon(t *testing.T, externalID string) (stop func()) {
	t.Helper()
	_, stop = startOpenCodeDaemonWith(t, externalID, 50*time.Millisecond)
	return stop
}

// startOpenCodeDaemonWith is startOpenCodeDaemon with an explicit sync
// interval, returning the *Daemon too. With an interval of an hour (jitter is
// then 0), only the first cycle (delay 0) and the final sync run during a
// test, which makes "which pass uploaded what" deterministic.
func startOpenCodeDaemonWith(t *testing.T, externalID string, interval time.Duration) (*Daemon, func()) {
	t.Helper()
	dm := New(Config{
		Provider:     provider.NameOpencode,
		ExternalID:   externalID,
		CWD:          t.TempDir(),
		SyncInterval: interval,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // also stops the daemon when a waitFor fails first
	errCh := make(chan error, 1)
	go func() { errCh <- dm.Run(ctx) }()
	return dm, func() {
		t.Helper()
		cancel()
		waitExit(t, errCh, "daemon did not exit")
	}
}

// preseedRootFile writes the root's materialized file with its one user
// message (msg_001_root_u), so the first sync cycle can init without
// waiting on the root collector's asynchronous first reconcile.
func preseedRootFile(t *testing.T, tmpDir, rootID string) {
	t.Helper()
	rootPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "messages.jsonl")
	if err := os.MkdirAll(filepath.Dir(rootPath), 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	line := `{"info":{"id":"msg_001_root_u","sessionID":"` + rootID + `","role":"user"},"parts":[]}` + "\n"
	if err := os.WriteFile(rootPath, []byte(line), 0600); err != nil {
		t.Fatalf("pre-seed root write: %v", err)
	}
}

// uploadedLines counts the lines uploaded so far for one backend file_name.
func uploadedLines(mock *mockBackend, fileName string) int {
	n := 0
	for _, c := range mock.getChunkRequests() {
		if c.FileName == fileName {
			n += len(c.Lines)
		}
	}
	return n
}

// materializedLines counts the lines in a materialized JSONL file, or 0 if
// it doesn't exist yet.
func materializedLines(path string) int {
	data, _ := os.ReadFile(path)
	return strings.Count(string(data), "\n")
}

func TestDaemonOpenCodeMaterializesAndUploads(t *testing.T) {
	const externalID = "ses_test"
	mock := newMockBackend(t)
	backend := httptest.NewServer(mock)
	defer backend.Close()

	// Build a fixture DB with two complete messages.
	db := opencodetest.NewDB(t)
	db.AddSession(externalID, "")
	db.AddMessage(externalID, "msg_1", opencodetest.UserTextMessage("hi"))
	db.AddPart("msg_1", "prt_1", opencodetest.TextPart("hi"))
	asst := opencodetest.AssistantMessageFinished("stop")
	asst["modelID"] = "claude-x"
	asst["providerID"] = "anthropic"
	db.AddMessage(externalID, "msg_2", asst)
	db.AddPart("msg_2", "prt_2", opencodetest.TextPart("yo"))

	// Point the production reader at the fixture via the env-var hook.
	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)
	stop := startOpenCodeDaemon(t, externalID)
	waitFor(t, func() bool { return uploadedLines(mock, "messages.jsonl") >= 2 }, "expected both messages uploaded")
	stop()

	// Materialized file exists with both complete messages.
	matPath := filepath.Join(tmpDir, ".confab", "opencode", externalID, "messages.jsonl")
	data, err := os.ReadFile(matPath)
	if err != nil {
		t.Fatalf("materialized file missing: %v", err)
	}
	if got := strings.Count(string(data), "\n"); got != 2 {
		t.Fatalf("materialized %d lines, want 2:\n%s", got, data)
	}

	// Init happened with the OpenCode provider + materialized transcript path.
	inits := mock.getInitRequests()
	if len(inits) == 0 {
		t.Fatal("expected an init request")
	}
	if inits[0].Provider != provider.NameOpencode {
		t.Errorf("init provider = %q, want %q", inits[0].Provider, provider.NameOpencode)
	}
	if inits[0].ExternalID != externalID {
		t.Errorf("init external_id = %q, want %q", inits[0].ExternalID, externalID)
	}
	if inits[0].TranscriptPath != matPath {
		t.Errorf("init transcript_path = %q, want %q", inits[0].TranscriptPath, matPath)
	}

	// Chunk uploaded as a transcript with both lines.
	chunks := mock.getChunkRequests()
	if len(chunks) == 0 {
		t.Fatal("expected a chunk upload")
	}
	total := 0
	for _, c := range chunks {
		if c.FileType != "transcript" {
			t.Errorf("chunk file_type = %q, want transcript", c.FileType)
		}
		total += len(c.Lines)
	}
	if total != 2 {
		t.Errorf("uploaded %d lines total, want 2", total)
	}
}

func TestDaemonOpenCodeNoEmptySession(t *testing.T) {
	const externalID = "ses_incomplete"
	mock := newMockBackend(t)
	backend := httptest.NewServer(mock)
	defer backend.Close()

	// Only an incomplete assistant message (no finish) -> nothing to emit.
	db := opencodetest.NewDB(t)
	db.AddSession(externalID, "")
	db.AddMessage(externalID, "msg_1", opencodetest.AssistantMessageStreaming())
	db.AddPart("msg_1", "prt_1", opencodetest.TextPart("..."))

	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)
	stop := startOpenCodeDaemon(t, externalID)
	// Nothing the daemon does here is observable (it must stay silent), so
	// this stays a sleep: an unlucky schedule can only weaken the absence
	// checks below, never fail them.
	time.Sleep(400 * time.Millisecond)
	stop()

	// No materialized file, so backendSyncEnabled stays false: no empty session.
	matPath := filepath.Join(tmpDir, ".confab", "opencode", externalID, "messages.jsonl")
	if _, err := os.Stat(matPath); !os.IsNotExist(err) {
		t.Errorf("expected no materialized file, stat err = %v", err)
	}
	if inits := mock.getInitRequests(); len(inits) != 0 {
		t.Errorf("expected no init (no complete message), got %d", len(inits))
	}
}

// ============================================================================
// CF-538: OpenCode subagent sidechain capture
// ============================================================================

// buildRootAndChildFixture seeds a fixture DB with one root + one child,
// each carrying one complete user message + reply. Returns the DB path.
//
// Message ids carry a numeric prefix (msg_001_..., msg_002_...) so the
// collector's HWM filter (`m.id > ?`) surfaces them in the intended order.
// Using a/u as suffixes would NOT order correctly — 'a' < 'u' lexically,
// so msg_<id>_a would be excluded after HWM landed on msg_<id>_u.
func buildRootAndChildFixture(t *testing.T, rootID, childID string) string {
	t.Helper()
	db := opencodetest.NewDB(t)
	db.AddSession(rootID, "")
	db.AddSession(childID, rootID)

	// Root: one complete user message.
	db.AddMessage(rootID, "msg_001_root_u", opencodetest.UserTextMessage("hi"))
	db.AddPart("msg_001_root_u", "prt_root_u", opencodetest.TextPart("hi"))

	// Child: one user message + one finished assistant message.
	db.AddMessage(childID, "msg_001_child_u", opencodetest.UserTextMessage("explore X"))
	db.AddPart("msg_001_child_u", "prt_child_u", opencodetest.TextPart("explore X"))
	asst := opencodetest.AssistantMessageFinished("stop")
	asst["modelID"] = "claude-x"
	asst["providerID"] = "anthropic"
	db.AddMessage(childID, "msg_002_child_a", asst)
	db.AddPart("msg_002_child_a", "prt_child_a", opencodetest.TextPart("found X"))

	return db.Path()
}

// TestDaemonOpenCodeChildSidechainSync asserts that when the backend
// advertises opencode_subagents=true, the daemon discovers a child
// session, materializes its messages into a per-child JSONL file under
// ~/.confab/opencode/<root>/children/<child>/, and uploads it as
// file_type=agent with backend file_name "opencode/<child>/messages.jsonl".
func TestDaemonOpenCodeChildSidechainSync(t *testing.T) {
	const rootID = "ses_root_cf538"
	const childID = "ses_child_cf538"
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: true}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	dbPath := buildRootAndChildFixture(t, rootID, childID)
	t.Setenv(provider.OpenCodeDBEnv, dbPath)

	tmpDir, _ := setupTestEnv(t, backend.URL)
	stop := startOpenCodeDaemon(t, rootID)
	waitFor(t, func() bool { return mock.chunksForFile("opencode/"+childID+"/messages.jsonl") > 0 },
		"expected a chunk for the child sidechain")
	stop()

	// Root materialized file exists.
	rootPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "messages.jsonl")
	if _, err := os.Stat(rootPath); err != nil {
		t.Fatalf("root materialized file missing: %v", err)
	}

	// Child materialized file exists at the nested location.
	childPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "children", childID, "messages.jsonl")
	childData, err := os.ReadFile(childPath)
	if err != nil {
		t.Fatalf("child materialized file missing: %v", err)
	}
	if got := strings.Count(string(childData), "\n"); got < 2 {
		t.Errorf("child materialized %d lines, want >= 2:\n%s", got, childData)
	}

	// Child chunk uploaded with path-encoded backend file_name + file_type=agent.
	chunks := mock.getChunkRequests()
	wantChildName := "opencode/" + childID + "/messages.jsonl"
	var sawChild bool
	for _, c := range chunks {
		if c.FileName == wantChildName {
			sawChild = true
			if c.FileType != "agent" {
				t.Errorf("child chunk file_type = %q, want \"agent\"", c.FileType)
			}
		}
	}
	if !sawChild {
		var seen []string
		for _, c := range chunks {
			seen = append(seen, c.FileName)
		}
		t.Errorf("no chunk uploaded for %q; saw: %v", wantChildName, seen)
	}
}

// TestDaemonOpenCodeChildRegisteredOnlyOnceMaterialized asserts that a child
// whose only message is still streaming is not tracked for upload until its
// materialized file exists (kata azde). Before that, sync cycles must neither
// upload it nor log a chunk-read error; once the message settles, the child
// uploads on a later cycle.
func TestDaemonOpenCodeChildRegisteredOnlyOnceMaterialized(t *testing.T) {
	const rootID = "ses_root_azde"
	const childID = "ses_child_azde"
	logDir := logger.SetupForTesting(t)
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: true}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	db := opencodetest.NewDB(t)
	db.AddSession(rootID, "").AddSession(childID, rootID)
	db.AddMessage(rootID, "msg_001_root_u", opencodetest.UserTextMessage("hi"))
	db.AddPart("msg_001_root_u", "prt_root_u", opencodetest.TextPart("hi"))
	db.AddMessage(childID, "msg_001_child_a", opencodetest.AssistantMessageStreaming())
	db.AddPart("msg_001_child_a", "prt_child_a", opencodetest.TextPart("..."))
	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)
	childPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "children", childID, "messages.jsonl")
	childName := "opencode/" + childID + "/messages.jsonl"
	readErrors := func() int {
		data, _ := os.ReadFile(filepath.Join(logDir, "confab.log"))
		return strings.Count(string(data), "Failed to read chunk")
	}

	stop := startOpenCodeDaemon(t, rootID)
	// The root's upload proves a discovery pass ran. The sleep adds several
	// more 50ms cycles; it can only weaken the absence checks, never fail them.
	waitFor(t, func() bool { return mock.chunksForFile("messages.jsonl") > 0 }, "expected the root upload")
	time.Sleep(250 * time.Millisecond)

	if _, err := os.Stat(childPath); !os.IsNotExist(err) {
		t.Fatalf("child with no complete message must not be materialized, stat err = %v", err)
	}
	if n := mock.chunksForFile(childName); n != 0 {
		t.Errorf("child with no complete message must not upload, got %d chunks", n)
	}
	if n := readErrors(); n != 0 {
		t.Errorf("unmaterialized child must not cause chunk-read errors, logged %d", n)
	}

	// The streaming message settles: the child's file appears and a later
	// cycle registers and uploads it.
	asst := opencodetest.AssistantMessageFinished("stop")
	asst["modelID"] = "claude-x"
	asst["providerID"] = "anthropic"
	db.UpdateMessage("msg_001_child_a", asst)
	waitFor(t, func() bool { return uploadedLines(mock, childName) >= 1 },
		"expected the child to upload once its message settled")
	stop()

	for _, c := range mock.getChunkRequests() {
		if c.FileName == childName && c.FileType != "agent" {
			t.Errorf("child chunk file_type = %q, want \"agent\"", c.FileType)
		}
	}
	if n := readErrors(); n != 0 {
		t.Errorf("child must not cause chunk-read errors, logged %d", n)
	}
}

// TestDaemonOpenCodeChildSidechainCapabilityGated asserts that when the
// backend reports opencode_subagents=false, no child sidechain
// uploads happen — only the root.
func TestDaemonOpenCodeChildSidechainCapabilityGated(t *testing.T) {
	const rootID = "ses_root_gated"
	const childID = "ses_child_gated"
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: false}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	dbPath := buildRootAndChildFixture(t, rootID, childID)
	t.Setenv(provider.OpenCodeDBEnv, dbPath)

	_, _ = setupTestEnv(t, backend.URL)
	stop := startOpenCodeDaemon(t, rootID)
	// Each sync cycle discovers descendants before it uploads, so the root's
	// upload proves a discovery pass ran. The sleep adds a few more cycles;
	// it can only weaken the absence check below, never fail it.
	waitFor(t, func() bool { return mock.chunksForFile("messages.jsonl") > 0 }, "expected the root upload")
	time.Sleep(100 * time.Millisecond)
	stop()

	wantChildName := "opencode/" + childID + "/messages.jsonl"
	for _, c := range mock.getChunkRequests() {
		if c.FileName == wantChildName {
			t.Errorf("child chunk uploaded despite capability=false: %+v", c)
		}
	}
}

// TestDaemonOpenCodeChildShutdownCancelsAllCollectors asserts the daemon's
// shutdown cancels every child collector goroutine and that a final
// reconcile fires for each — late-arriving messages must reach disk before
// the daemon exits (mirrors CF-545's root-collector guarantee).
func TestDaemonOpenCodeChildShutdownCancelsAllCollectors(t *testing.T) {
	const rootID = "ses_root_shutdown"
	const childA = "ses_child_A_shutdown"
	const childB = "ses_child_B_shutdown"
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: true}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	// Fixture: 2 children, each with 1 complete message at start.
	// Message IDs use numeric prefixes so subsequent "late" messages sort
	// lexicographically AFTER the initial ones — the collector's HWM is a
	// strict `>` filter, so a late message must lex-greater than the HWM.
	db := opencodetest.NewDB(t)
	db.AddSession(rootID, "").AddSession(childA, rootID).AddSession(childB, rootID)
	db.AddMessage(rootID, "msg_001_root_u", opencodetest.UserTextMessage("hi"))
	db.AddPart("msg_001_root_u", "prt_root_u", opencodetest.TextPart("hi"))
	for _, ch := range []string{childA, childB} {
		mid := "msg_001_" + ch + "_u"
		db.AddMessage(ch, mid, opencodetest.UserTextMessage("u "+ch))
		db.AddPart(mid, "prt_"+ch+"_u", opencodetest.TextPart("u "+ch))
	}
	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)
	childAPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "children", childA, "messages.jsonl")

	stop := startOpenCodeDaemon(t, rootID)

	// Let the daemon discover children + materialize first lines.
	waitFor(t, func() bool { return materializedLines(childAPath) >= 1 },
		"expected child A's first message materialized")

	// Add a late message to childA — must be caught by the final reconcile
	// during shutdown, NOT silently dropped. The msg id MUST sort
	// lexicographically AFTER the initial msg_001 so the collector's HWM
	// `m.id > ?` filter surfaces it.
	asst := opencodetest.AssistantMessageFinished("stop")
	asst["modelID"] = "claude-x"
	asst["providerID"] = "anthropic"
	lateMID := "msg_002_" + childA + "_late"
	db.AddMessage(childA, lateMID, asst)
	db.AddPart(lateMID, "prt_late", opencodetest.TextPart("late"))

	// Trigger shutdown. A hang here means child collectors may be hung.
	stop()

	// childA's materialized file should contain BOTH lines.
	data, err := os.ReadFile(childAPath)
	if err != nil {
		t.Fatalf("child A materialized file missing: %v", err)
	}
	if got := strings.Count(string(data), "\n"); got != 2 {
		t.Errorf("child A materialized %d lines, want 2 (final reconcile missed late message):\n%s", got, data)
	}
}

// TestDaemonOpenCodeChildSidechainResume asserts that a daemon restart
// against an OpenCode session with an existing per-child materialized
// file does not re-upload already-synced lines, and does upload any
// genuinely new ones.
func TestDaemonOpenCodeChildSidechainResume(t *testing.T) {
	const rootID = "ses_root_resume"
	const childID = "ses_child_resume"
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: true}
	// Pre-seed the backend's known files so it reports the child file already
	// has 1 line synced; resume must respect that.
	mock.initResponse.Files = map[string]sync.FileState{
		"messages.jsonl": {LastSyncedLine: 0},
		"opencode/" + childID + "/messages.jsonl": {LastSyncedLine: 1},
	}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	dbPath := buildRootAndChildFixture(t, rootID, childID)
	t.Setenv(provider.OpenCodeDBEnv, dbPath)

	tmpDir, _ := setupTestEnv(t, backend.URL)

	// Pre-populate the child materialized file with 1 line, simulating a
	// previous daemon run that already uploaded msg_001_child_u. The line's
	// info.id must match the fixture's id so the collector's seed() walks
	// past it on resume.
	childPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "children", childID, "messages.jsonl")
	if err := os.MkdirAll(filepath.Dir(childPath), 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	preLine := `{"info":{"id":"msg_001_child_u","sessionID":"` + childID + `","role":"user"},"parts":[]}` + "\n"
	if err := os.WriteFile(childPath, []byte(preLine), 0600); err != nil {
		t.Fatalf("pre-seed write: %v", err)
	}

	stop := startOpenCodeDaemon(t, rootID)
	waitFor(t, func() bool { return uploadedLines(mock, "opencode/"+childID+"/messages.jsonl") >= 1 },
		"expected the child's new line uploaded on resume")
	stop()

	// Only the assistant message (msg_002_child_a) should have been uploaded —
	// the user message at line 1 was already counted as synced by the backend.
	wantChildName := "opencode/" + childID + "/messages.jsonl"
	var lines int
	for _, c := range mock.getChunkRequests() {
		if c.FileName == wantChildName {
			lines += len(c.Lines)
		}
	}
	if lines != 1 {
		t.Errorf("uploaded %d child lines on resume, want 1 (resume should skip already-synced)", lines)
	}
}

// TestDaemonOpenCodeFinalReconcileCatchesLateMessages asserts that messages
// written to the SQLite DB after the collector's last poll but before shutdown
// are materialized and uploaded (CF-545).
func TestDaemonOpenCodeFinalReconcileCatchesLateMessages(t *testing.T) {
	const externalID = "ses_late"
	mock := newMockBackend(t)
	backend := httptest.NewServer(mock)
	defer backend.Close()

	// Build a fixture DB with only msg_1 initially.
	db := opencodetest.NewDB(t)
	db.AddSession(externalID, "")
	db.AddMessage(externalID, "msg_1", opencodetest.UserTextMessage("hi"))
	db.AddPart("msg_1", "prt_1", opencodetest.TextPart("hi"))

	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)

	// Start the daemon with a short sync interval so the collector polls quickly.
	stop := startOpenCodeDaemon(t, externalID)

	// Wait for the first collector poll to materialize msg_1. Init only
	// happens once the materialized file exists, and the shutdown's final
	// sync only runs after init, so wait for init.
	waitFor(t, func() bool { return len(mock.getInitRequests()) > 0 }, "expected init after msg_1 materialized")

	// Now add msg_2 to the DB — simulating a message arriving after the last poll.
	asst := opencodetest.AssistantMessageFinished("stop")
	asst["modelID"] = "claude-x"
	asst["providerID"] = "anthropic"
	db.AddMessage(externalID, "msg_2", asst)
	db.AddPart("msg_2", "prt_2", opencodetest.TextPart("yo"))

	// Cancel — triggers shutdown with final reconcile.
	stop()

	// Materialized file should contain both messages.
	matPath := filepath.Join(tmpDir, ".confab", "opencode", externalID, "messages.jsonl")
	data, err := os.ReadFile(matPath)
	if err != nil {
		t.Fatalf("materialized file missing: %v", err)
	}
	if got := strings.Count(string(data), "\n"); got != 2 {
		t.Fatalf("materialized %d lines, want 2 (final reconcile should have caught msg_2):\n%s", got, data)
	}

	// Both lines were uploaded.
	chunks := mock.getChunkRequests()
	if len(chunks) == 0 {
		t.Fatal("expected a chunk upload")
	}
	total := 0
	for _, c := range chunks {
		total += len(c.Lines)
	}
	if total != 2 {
		t.Errorf("uploaded %d lines total, want 2", total)
	}
}

// ============================================================================
// kata tfq0: late-subagent shutdown race, same-pass child upload, state path
// ============================================================================

// TestDaemonOpenCodeLateChildUploadedInFinalSync asserts that a subagent first
// seen during the final sync (created after the last regular cycle) is
// materialized once, synchronously, and uploaded by that final sync, with no
// collector goroutine started after the collectors were cancelled.
func TestDaemonOpenCodeLateChildUploadedInFinalSync(t *testing.T) {
	const rootID = "ses_root_late"
	const childID = "ses_child_late"
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: true}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	db := opencodetest.NewDB(t)
	db.AddSession(rootID, "")
	db.AddMessage(rootID, "msg_001_root_u", opencodetest.UserTextMessage("hi"))
	db.AddPart("msg_001_root_u", "prt_root_u", opencodetest.TextPart("hi"))
	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)
	preseedRootFile(t, tmpDir, rootID)
	childPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "children", childID, "messages.jsonl")
	childName := "opencode/" + childID + "/messages.jsonl"

	dm, stop := startOpenCodeDaemonWith(t, rootID, time.Hour)
	// Cycle 1 (the only regular cycle in an hour) uploads the root and finds
	// no child.
	waitFor(t, func() bool { return uploadedLines(mock, "messages.jsonl") >= 1 }, "expected the root upload")

	// The subagent appears after the last regular cycle: only the final
	// sync can discover it.
	db.AddSession(childID, rootID)
	db.AddMessage(childID, "msg_001_child_u", opencodetest.UserTextMessage("explore X"))
	db.AddPart("msg_001_child_u", "prt_child_u", opencodetest.TextPart("explore X"))
	stop()

	if got := uploadedLines(mock, childName); got != 1 {
		t.Errorf("late child must be uploaded by the final sync: uploaded %d lines, want 1", got)
	}
	for _, c := range mock.getChunkRequests() {
		if c.FileName == childName && c.FileType != "agent" {
			t.Errorf("late child chunk file_type = %q, want \"agent\"", c.FileType)
		}
	}
	if got := materializedLines(childPath); got != 1 {
		t.Errorf("late child materialized %d lines, want 1", got)
	}
	if _, ok := childEntry(dm, childID); ok {
		t.Error("late child must not get a collector goroutine after collectors were cancelled")
	}
}

// TestDaemonOpenCodeNewChildUploadedInSamePass asserts that a child
// discovered during a regular cycle is materialized synchronously, so the
// same cycle registers and uploads it (instead of one sync interval later),
// and that its background collector does not re-emit the primed lines.
func TestDaemonOpenCodeNewChildUploadedInSamePass(t *testing.T) {
	const rootID = "ses_root_samepass"
	const childID = "ses_child_samepass"
	mock := newMockBackend(t)
	mock.Caps = &sync.Capabilities{OpencodeSubagents: true}
	backend := httptest.NewServer(mock)
	defer backend.Close()

	t.Setenv(provider.OpenCodeDBEnv, buildRootAndChildFixture(t, rootID, childID))
	tmpDir, _ := setupTestEnv(t, backend.URL)
	preseedRootFile(t, tmpDir, rootID)
	childPath := filepath.Join(tmpDir, ".confab", "opencode", rootID, "children", childID, "messages.jsonl")
	childName := "opencode/" + childID + "/messages.jsonl"

	dm, stop := startOpenCodeDaemonWith(t, rootID, time.Hour)
	// With an hour interval only cycle 1 can upload before stop().
	waitFor(t, func() bool { return uploadedLines(mock, childName) >= 2 },
		"new child must be uploaded in the same sync pass that discovered it")
	if _, ok := childEntry(dm, childID); !ok {
		t.Error("a child discovered while running must get a collector goroutine")
	}
	stop()

	if got := uploadedLines(mock, childName); got != 2 {
		t.Errorf("uploaded %d child lines, want exactly 2 (no duplicate from the collector)", got)
	}
	if got := materializedLines(childPath); got != 2 {
		t.Errorf("child materialized %d lines, want exactly 2 (no duplicate from the collector)", got)
	}
}

// TestDaemonOpenCodeStateRecordsMaterializedPath asserts the daemon's state
// file (shown by `confab sync status`) records the materialized path, even
// before any complete message or backend init.
func TestDaemonOpenCodeStateRecordsMaterializedPath(t *testing.T) {
	const externalID = "ses_state_path"
	mock := newMockBackend(t)
	backend := httptest.NewServer(mock)
	defer backend.Close()

	db := opencodetest.NewDB(t)
	db.AddSession(externalID, "")
	db.AddMessage(externalID, "msg_1", opencodetest.AssistantMessageStreaming())
	db.AddPart("msg_1", "prt_1", opencodetest.TextPart("..."))
	t.Setenv(provider.OpenCodeDBEnv, db.Path())

	tmpDir, _ := setupTestEnv(t, backend.URL)
	_, stop := startOpenCodeDaemonWith(t, externalID, time.Hour)
	defer stop()

	var state *State
	waitFor(t, func() bool {
		s, err := LoadStateForProvider(provider.NameOpencode, externalID)
		if err != nil || s == nil {
			return false
		}
		state = s
		return true
	}, "expected the daemon to save its state file")

	want := filepath.Join(tmpDir, ".confab", "opencode", externalID, "messages.jsonl")
	if state.TranscriptPath != want {
		t.Errorf("state transcript_path = %q, want the materialized path %q", state.TranscriptPath, want)
	}
	if inits := mock.getInitRequests(); len(inits) != 0 {
		t.Errorf("expected no init (no complete message), got %d", len(inits))
	}
}
