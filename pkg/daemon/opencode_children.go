package daemon

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
	pkgsync "github.com/ConfabulousDev/confab/pkg/sync"
)

// CF-538: OpenCode subagent sessions as sidechain files.
//
// The daemon owns N+1 collector goroutines for an OpenCode session: one
// for the root (created in daemon.go's Run) and one per discovered
// descendant (created lazily here on demand). Each child collector polls
// the SAME SQLite DB the root reads from, materializes complete messages
// into a per-child JSONL under the root's nested directory, and lets the
// ordinary file-sync pipeline upload it.
//
// Discovery flows through provider.Opencode.DiscoverDescendants, which the
// engine calls each SyncAll cycle. The provider's per-cycle call lands on
// opencodeRegistrar.RegisterOpencodeChild defined below.
//
// A new child is materialized synchronously before its goroutine starts, so
// the discovering SyncAll registers and uploads it in the same pass. Once
// shutdown has stopped the collectors, a child first seen by the final sync
// gets no goroutine: it is materialized once, synchronously, so the final
// sync uploads it and nothing appends to it afterwards (kata tfq0).

// childPrimeTimeout bounds the synchronous first reconcile of a child
// discovered while the daemon runs. It matches the provider's descendant
// listing bound; a healthy read takes milliseconds.
const childPrimeTimeout = 10 * time.Second

// opencodeRegistrar is the daemon's provider.OpencodeDescendantRegistrar
// implementation. It satisfies DescendantRegistrar by delegating to the
// engine's *FileTracker (IsTracked / RegisterCodexRollout — the latter is
// never invoked for OpenCode, but the interface embedding forces us to
// expose it), and implements the OpenCode-specific extension by talking
// to the daemon's child-collector pool and the engine's capability cache.
type opencodeRegistrar struct {
	tracker *pkgsync.FileTracker
	engine  *pkgsync.Engine
	daemon  *Daemon
}

// Compile-time assertion: opencodeRegistrar satisfies the provider's
// OpenCode-specific descendant registrar interface, which itself embeds
// DescendantRegistrar. If the interface ever grows a method, this line
// fails to compile until the registrar grows it too.
var _ provider.OpencodeDescendantRegistrar = (*opencodeRegistrar)(nil)

func newOpencodeRegistrar(t *pkgsync.FileTracker, e *pkgsync.Engine, d *Daemon) *opencodeRegistrar {
	return &opencodeRegistrar{tracker: t, engine: e, daemon: d}
}

// IsTracked delegates to the engine's FileTracker. Part of
// DescendantRegistrar; OpenCode's DiscoverDescendants does not currently
// call it, but the interface requires the method.
func (r *opencodeRegistrar) IsTracked(fileName string) bool {
	return r.tracker.IsTracked(fileName)
}

// RegisterCodexRollout is required by DescendantRegistrar but never
// invoked for OpenCode (only Codex's DiscoverDescendants calls it).
// Implemented as a no-op for interface satisfaction.
func (r *opencodeRegistrar) RegisterCodexRollout(string, string, bool, provider.CodexRolloutMetadata) {
}

// RegisterOpencodeChild materializes the child (CF-538) and, once its file
// exists, registers it (path-encoded backend file_name =
// "opencode/<childID>/messages.jsonl", file_type = "agent").
//
// ensureChildMaterialized writes the file before returning whenever the
// child has a complete message, so the discovering cycle registers and
// uploads it. A child with no complete message yet has no file, so
// registration is skipped silently (kata azde): tracking a missing file
// would fail every sync cycle's read. Discovery runs every cycle, so the
// child is registered on the first cycle after its file appears.
//
// Idempotent on all three layers: capability check is constant-time
// against the engine's cache, ensureChildMaterialized is a no-op if a
// collector goroutine already exists for the child id, and
// RegisterSidechainFile returns false (and preserves the sync position)
// when the name is already tracked.
//
// When the capability flag is off, both register and materialize no-op
// silently — the engine has already logged the capability state once via
// resolveCaps.
func (r *opencodeRegistrar) RegisterOpencodeChild(childID, localPath string) {
	if !r.engine.OpencodeChildFilesAllowed() {
		return
	}
	r.daemon.ensureChildMaterialized(childID, localPath)
	if _, err := os.Stat(localPath); err != nil {
		return
	}
	name := provider.OpencodeChildBackendName(childID)
	r.tracker.RegisterSidechainFile(localPath, name, "agent")
}

// ensureChildMaterialized brings the child's materialized file up to date
// and keeps it current until shutdown. Idempotent: a no-op if a collector
// goroutine already exists for childID (running, or wedged past the stop
// ceiling — never a second writer).
//
// While the daemon runs, it reconciles the child once synchronously (so the
// caller's os.Stat sees the file this pass), then starts a collector
// goroutine under childCollectorBase. The collector re-seeds from the file,
// so it re-emits nothing. Each collector shares the daemon's
// *OpenCodeDBReader and the root's poll cadence.
//
// After stopChildCollectors it starts no goroutine: it reconciles the child
// once, bounded by the deadline every late child shares, so the final sync
// uploads it and nothing appends to the file after the final read.
//
// The whole body holds childCollectorsMu, including the bounded SQLite read,
// so the stopped-or-not decision, the reconcile and the goroutine start are
// one critical section against stopChildCollectors: a child is either in its
// snapshot (and waited on) or takes the late path. The lock is uncontended in
// practice: stopChildCollectors runs on the main goroutine before the final
// SyncAll starts, and regular cycles run on the main goroutine too.
func (d *Daemon) ensureChildMaterialized(childID, localPath string) {
	d.childCollectorsMu.Lock()
	defer d.childCollectorsMu.Unlock()
	if _, ok := d.childCollectors[childID]; ok {
		return
	}

	if d.childCollectorsStopped {
		logger.Info("OpenCode child first seen at shutdown; materializing once: session=%s", childID)
		ctx, cancel := context.WithDeadline(context.Background(), d.lateChildDeadline)
		defer cancel()
		if _, err := provider.MaterializeOpenCodeSession(ctx, d.dbReader, childID, localPath, 0); err != nil {
			logger.Warn("OpenCode child %s: materialize at shutdown failed (captured on resume): %v", childID, err)
		}
		return
	}

	// A failure here is retried at once by the collector goroutine, which
	// owns the Warn cadence, so it only logs at Debug.
	ctx, cancel := context.WithTimeout(context.Background(), childPrimeTimeout)
	_, err := provider.MaterializeOpenCodeSession(ctx, d.dbReader, childID, localPath, 0)
	cancel()
	if err != nil {
		logger.Debug("OpenCode child %s: first reconcile failed; collector will retry: %v", childID, err)
	}

	if d.childCollectors == nil {
		d.childCollectors = make(map[string]chan struct{})
	}
	done := make(chan struct{})
	d.childCollectors[childID] = done
	collector := provider.NewOpenCodeCollector(d.dbReader, childID, localPath, d.syncInterval)
	logger.Info("Discovered OpenCode child: session=%s path=%s", childID, localPath)
	go func() {
		defer close(done)
		if err := collector.Run(d.childCollectorBase); err != nil && !errors.Is(err, context.Canceled) {
			logger.Warn("OpenCode child collector exited: session=%s err=%v", childID, err)
		}
	}()
}

// waitForCollectors waits for the root collector + every child collector
// done channel, capped at a single shared timeout. If the timeout elapses
// before all channels close, logs a Warn and returns — the daemon proceeds
// with the final sync regardless, so a wedged collector cannot block
// shutdown indefinitely.
func waitForCollectors(rootDone chan struct{}, childDones []chan struct{}, timeout time.Duration) {
	deadline := time.After(timeout)
	all := append([]chan struct{}{rootDone}, childDones...)
	for _, done := range all {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-deadline:
			logger.Warn("OpenCode collector did not stop within %v; proceeding with final sync", timeout)
			return
		}
	}
}

// stopChildCollectors marks child collectors stopped, sets the deadline
// every late child shares (half the final sync's budget, so late children
// cannot starve the root's upload however many there are), cancels every
// child collector, and returns their done channels so shutdown() can wait
// on them outside the mutex. One critical section with
// ensureChildMaterialized: no child can start a goroutine after this
// returns, and every child started before is in the snapshot.
func (d *Daemon) stopChildCollectors() []chan struct{} {
	d.childCollectorsMu.Lock()
	defer d.childCollectorsMu.Unlock()
	d.childCollectorsStopped = true
	d.lateChildDeadline = time.Now().Add(shutdownTimeout / 2)
	d.childCollectorCancel()
	dones := make([]chan struct{}, 0, len(d.childCollectors))
	for _, done := range d.childCollectors {
		dones = append(dones, done)
	}
	return dones
}
