package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/opencodetest"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

const testChildID = "ses_child_unit"

// newChildTestDaemon builds an OpenCode daemon with just the fields the child
// collector code uses: a DB reader over a fixture where testChildID has two
// complete messages, and a live childCollectorBase. Returns the daemon and
// the child's materialized path.
func newChildTestDaemon(t *testing.T) (*Daemon, string) {
	t.Helper()
	db := opencodetest.NewDB(t)
	db.AddSession("ses_root_unit", "").AddSession(testChildID, "ses_root_unit")
	db.AddMessage(testChildID, "msg_001_u", opencodetest.UserTextMessage("explore X"))
	db.AddPart("msg_001_u", "prt_001", opencodetest.TextPart("explore X"))
	asst := opencodetest.AssistantMessageFinished("stop")
	asst["modelID"] = "claude-x"
	asst["providerID"] = "anthropic"
	db.AddMessage(testChildID, "msg_002_a", asst)
	db.AddPart("msg_002_a", "prt_002", opencodetest.TextPart("found X"))

	d := &Daemon{
		providerName: provider.NameOpencode,
		syncInterval: time.Hour,
		dbReader:     provider.NewOpenCodeDBReader(db.Path()),
	}
	d.childCollectorBase, d.childCollectorCancel = context.WithCancel(context.Background())
	t.Cleanup(d.childCollectorCancel)
	return d, filepath.Join(t.TempDir(), "children", testChildID, "messages.jsonl")
}

// childEntry returns the done channel of childID's collector goroutine, and
// whether the daemon started one.
func childEntry(d *Daemon, childID string) (chan struct{}, bool) {
	d.childCollectorsMu.Lock()
	defer d.childCollectorsMu.Unlock()
	done, ok := d.childCollectors[childID]
	return done, ok
}

func childEntryCount(d *Daemon) int {
	d.childCollectorsMu.Lock()
	defer d.childCollectorsMu.Unlock()
	return len(d.childCollectors)
}

// waitClosed fails the test unless done closes within a generous bound.
func waitClosed(t *testing.T, done chan struct{}, msg string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(daemonWaitTimeout):
		t.Fatal(msg)
	}
}

func TestEnsureChildMaterializedWritesFileBeforeReturning(t *testing.T) {
	d, childPath := newChildTestDaemon(t)

	d.ensureChildMaterialized(testChildID, childPath)

	if got := materializedLines(childPath); got != 2 {
		t.Fatalf("child file must hold both complete messages when ensureChildMaterialized returns, got %d lines", got)
	}
	done, ok := childEntry(d, testChildID)
	if !ok {
		t.Fatal("a child seen while running must get a collector goroutine")
	}

	// A second call is a no-op: same single entry, same goroutine.
	d.ensureChildMaterialized(testChildID, childPath)
	if n := childEntryCount(d); n != 1 {
		t.Errorf("second call must not add an entry, have %d", n)
	}
	if again, _ := childEntry(d, testChildID); again != done {
		t.Error("second call must not replace the running collector")
	}

	dones := d.stopChildCollectors()
	if len(dones) != 1 || dones[0] != done {
		t.Fatalf("stopChildCollectors must return the running collector's done channel, got %v", dones)
	}
	waitClosed(t, done, "child collector must exit once collectors are stopped")
	if got := materializedLines(childPath); got != 2 {
		t.Errorf("collector must not duplicate primed lines, file has %d lines", got)
	}
}

func TestEnsureChildMaterializedAfterStopMaterializesOnceWithoutGoroutine(t *testing.T) {
	d, childPath := newChildTestDaemon(t)
	if dones := d.stopChildCollectors(); len(dones) != 0 {
		t.Fatalf("no collectors were running, got %d done channels", len(dones))
	}

	d.ensureChildMaterialized(testChildID, childPath)

	if got := materializedLines(childPath); got != 2 {
		t.Errorf("a child first seen after stop must be materialized synchronously, got %d lines", got)
	}
	if _, ok := childEntry(d, testChildID); ok {
		t.Error("a child first seen after stop must not get a collector goroutine")
	}
}

func TestEnsureChildMaterializedAfterStopHonoursSharedDeadline(t *testing.T) {
	d, childPath := newChildTestDaemon(t)
	d.stopChildCollectors()
	// The late-child deadline is absolute and shared: once it has passed,
	// every later child gives up at once instead of getting a fresh budget.
	d.childCollectorsMu.Lock()
	d.lateChildDeadline = time.Now().Add(-time.Second)
	d.childCollectorsMu.Unlock()

	start := time.Now()
	d.ensureChildMaterialized(testChildID, childPath)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("a child past the shared deadline must return promptly, took %v", elapsed)
	}
	if _, err := os.Stat(childPath); !os.IsNotExist(err) {
		t.Errorf("a child past the shared deadline must not be materialized, stat err = %v", err)
	}
	if _, ok := childEntry(d, testChildID); ok {
		t.Error("a child past the shared deadline must not get a collector goroutine")
	}
}

func TestStopChildCollectorsSetsDeadlineWithinShutdownBudget(t *testing.T) {
	d, _ := newChildTestDaemon(t)
	before := time.Now()
	d.stopChildCollectors()
	d.childCollectorsMu.Lock()
	stopped, deadline := d.childCollectorsStopped, d.lateChildDeadline
	d.childCollectorsMu.Unlock()

	if !stopped {
		t.Error("stopChildCollectors must mark collectors stopped")
	}
	if deadline.Before(before) || deadline.After(time.Now().Add(shutdownTimeout/2)) {
		t.Errorf("late-child deadline %v must be half the shutdown budget from stop (%v)", deadline, before)
	}
	if d.childCollectorBase.Err() == nil {
		t.Error("stopChildCollectors must cancel the child collector context")
	}
}

func TestEnsureChildMaterializedNeverStartsSecondWriterForWedgedCollector(t *testing.T) {
	d, childPath := newChildTestDaemon(t)
	// A collector that never exits (wedged past the stop ceiling).
	wedged := make(chan struct{})
	d.childCollectors = map[string]chan struct{}{testChildID: wedged}
	d.stopChildCollectors()

	d.ensureChildMaterialized(testChildID, childPath)

	if _, err := os.Stat(childPath); !os.IsNotExist(err) {
		t.Errorf("a child with a wedged collector must not get a second writer, stat err = %v", err)
	}
}

func TestWaitForCollectorsHonoursCeiling(t *testing.T) {
	start := time.Now()
	waitForCollectors(nil, []chan struct{}{make(chan struct{})}, 50*time.Millisecond)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("waitForCollectors must give up at its ceiling, took %v", elapsed)
	}
}
