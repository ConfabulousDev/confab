package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/ConfabulousDev/confab/pkg/confabpath"
	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/http"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
	pkgsync "github.com/ConfabulousDev/confab/pkg/sync"
)

const (
	// DefaultSyncInterval is the base interval for syncing files
	DefaultSyncInterval = 30 * time.Second

	// syncIntervalJitter is random jitter added to sync interval (0 to this value)
	syncIntervalJitter = 5 * time.Second

	// initialWaitTimeout is how long to wait for transcript file to appear
	initialWaitTimeout = 60 * time.Second

	// initialWaitPollInterval is how often to check for transcript file
	initialWaitPollInterval = 2 * time.Second

	// maxConsecutiveNotFound is how many consecutive 404 errors before stopping.
	// This handles the case where a session is deleted from the backend.
	maxConsecutiveNotFound = 3

	// collectorShutdownTimeout is the single ceiling for waiting on the root
	// OpenCode collector plus every child collector to finish during shutdown
	// (CF-538). If a collector is wedged, we log and proceed to final sync.
	collectorShutdownTimeout = 2 * time.Second
)

// parentCheckInterval is how often the parent-PID monitor goroutine
// (CF-549 R6) probes the parent process for liveness. Independent of
// syncInterval so a hung SyncAll cannot delay shutdown after parent
// death. Var (not const) so tests can shorten it; production paths
// never modify it.
var parentCheckInterval = 5 * time.Second

// shutdownTimeout is the maximum time to wait for final sync during shutdown.
// If the backend is slow or unresponsive, we give up and clean up anyway.
// This is a var (not const) to allow tests to override it.
var shutdownTimeout = 30 * time.Second

// Daemon is the background sync process.
//
// The daemon is resilient to backend unavailability - it will keep running
// and retry connecting to the backend on each sync interval. Once connected,
// it will sync any accumulated changes.
//
// If ParentPID is set, the daemon monitors the parent process and shuts down
// gracefully when it exits. This handles cases where Claude Code crashes or
// is killed without firing the SessionEnd hook.
//
// For OpenCode, transcriptPath starts empty; Run sets it, before the first
// state save, to the local file the SQLite-backed collector goroutine
// materializes. The collector reads from OpenCode's local SQLite DB; the
// daemon does not hold a per-session server URL.
type Daemon struct {
	providerName   string
	externalID     string
	transcriptPath string
	cwd            string
	configDir      string // canonical provider config dir; "" = default binding (kata hpec)
	model          string // session-constant LLM model (Cursor only); forwarded to the engine
	parentPID      int
	syncInterval   time.Duration
	syncJitter     time.Duration

	state               *State
	engine              *pkgsync.Engine
	consecutiveNotFound int // tracks consecutive 404 errors for session deletion detection

	// skipFinalSync is set when the daemon exits because sync is disabled
	// (kata 2n1f): shutdown then cleans up without uploading.
	skipFinalSync bool

	// collectorCancel stops the OpenCode collector goroutine (nil for
	// Claude/Codex); collectorDone closes when that goroutine has exited.
	// shutdown() cancels then waits on these so the final sync reads a quiesced
	// materialized file (no concurrent append).
	collectorCancel context.CancelFunc
	collectorDone   chan struct{}

	// parentDeathCh is closed by the monitorParent goroutine (CF-549 R6)
	// when the daemon's parent process is detected dead. The main loop's
	// select drains it and triggers shutdown with reason "parent process
	// exited". Unused when parentPID == 0 (no parent monitoring requested).
	parentDeathCh chan struct{}

	// CF-538 OpenCode subagent sidechain capture --------------------------

	// dbReader is the OpenCode SQLite reader shared by the root collector
	// AND every child collector. Resolved once at daemon Run start. Nil on
	// Claude/Codex daemons.
	dbReader *provider.OpenCodeDBReader

	// childCollectorBase is the parent context for every per-descendant
	// child-collector goroutine. Derived from the daemon's main Run ctx so
	// a parent context cancellation tears down everything together.
	// childCollectorCancel cancels this context (and therefore every child)
	// at shutdown.
	childCollectorBase   context.Context
	childCollectorCancel context.CancelFunc

	// childCollectors maps childSessionID → the done channel of its collector
	// goroutine (closed when it exits). Nil until ensureChildMaterialized
	// first starts one.
	//
	// childCollectorsStopped is set by stopChildCollectors at shutdown; from
	// then on a newly discovered child gets no goroutine but is materialized
	// once, synchronously, bounded by the shared lateChildDeadline (kata tfq0).
	//
	// All three are guarded by childCollectorsMu.
	childCollectors        map[string]chan struct{}
	childCollectorsStopped bool
	lateChildDeadline      time.Time
	childCollectorsMu      sync.Mutex
}

// Config holds daemon configuration
type Config struct {
	Provider           string
	ExternalID         string
	TranscriptPath     string
	CWD                string
	ConfigDir          string // canonical provider config dir; "" = default binding (kata hpec)
	Model              string // session-constant LLM model (Cursor only); stamped onto transcript chunk metadata (spm9)
	ParentPID          int    // Claude Code process ID to monitor (0 to disable)
	SyncInterval       time.Duration
	SyncIntervalJitter time.Duration // 0 to disable jitter (for testing)
}

// New creates a new daemon instance
func New(cfg Config) *Daemon {
	interval := cfg.SyncInterval
	if interval == 0 {
		interval = DefaultSyncInterval
	}

	jitter := cfg.SyncIntervalJitter
	if jitter == 0 && cfg.SyncInterval == 0 {
		// Only use default jitter if using default interval
		jitter = syncIntervalJitter
	}

	providerName := cfg.Provider
	if providerName == "" {
		providerName = provider.NameClaudeCode
	}

	return &Daemon{
		providerName:   providerName,
		externalID:     cfg.ExternalID,
		transcriptPath: cfg.TranscriptPath,
		cwd:            cfg.CWD,
		configDir:      cfg.ConfigDir,
		model:          cfg.Model,
		parentPID:      cfg.ParentPID,
		syncInterval:   interval,
		syncJitter:     jitter,
		parentDeathCh:  make(chan struct{}),
	}
}

// monitorParent polls the parent PID at parentCheckInterval and closes
// parentDeathCh when it detects the parent has exited. Returns when the
// context is cancelled (Run cancels it on every return path) or when parent
// death is detected (after closing the channel). CF-549 R6: moved out of the sync
// main loop so a hung SyncAll cannot delay shutdown.
func (d *Daemon) monitorParent(ctx context.Context) {
	ticker := time.NewTicker(parentCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !isProcessRunning(d.parentPID) {
				logger.Info("Parent process %d exited; signaling shutdown", d.parentPID)
				close(d.parentDeathCh)
				return
			}
		}
	}
}

// Run starts the daemon and blocks until it shuts down: on ctx cancellation
// (how callers and tests stop it), a termination signal, parent exit, sync
// being disabled, or the backend session being deleted.
func (d *Daemon) Run(ctx context.Context) error {
	// Set session context for all log lines
	logger.SetSession(d.externalID, "")

	logger.Info("Daemon starting: transcript=%s interval=%v", d.transcriptPath, d.syncInterval)

	// Setup signal handling as early as possible to catch signals during
	// initialization (waiting for transcript, backend init).
	// See daemon_test.go for rationale.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	// Wait for transcript file to exist before doing anything else.
	// Don't save state or set up panic handlers until we have a transcript.
	if err := d.waitForTranscript(ctx, sigCh); err != nil {
		return err
	}

	// OpenCode has no upstream file to tail: derive the local materialized
	// path the collector (started below) writes, and the SQLite reader it
	// polls (~/.local/share/opencode/opencode.db or CONFAB_OPENCODE_DB).
	// Derived after waitForTranscript, which treats the empty path as "OpenCode:
	// skip the wait" (the file only appears once the collector runs), and
	// before the state save, so `confab sync status` shows the path (kata tfq0).
	if d.providerName == provider.NameOpencode {
		path, err := openCodeMaterializedPath(d.externalID)
		if err != nil {
			return fmt.Errorf("failed to derive OpenCode materialized path: %w", err)
		}
		d.transcriptPath = path
		dbPath, err := provider.OpenCodeDBPath()
		if err != nil {
			return fmt.Errorf("failed to resolve OpenCode db path: %w", err)
		}
		d.dbReader = provider.NewOpenCodeDBReader(dbPath)
	}

	// Save state for duplicate detection. Done after transcript exists so we
	// don't leave stale state files for sessions that never produced transcripts.
	d.state = NewStateForProvider(d.providerName, d.externalID, d.transcriptPath, d.cwd, d.parentPID)
	if err := d.state.Save(); err != nil {
		logger.Warn("Failed to save initial state: %v", err)
	}

	// Checked only AFTER the state file is saved (kata 2n1f): a daemon that
	// `confab disable` did not see in its listing saved its state after the
	// listing, so this read necessarily happens after the flag was written.
	if d.syncDisabled() {
		return d.shutdownSyncDisabled()
	}

	// Start the OpenCode root collector: it appends each complete message to
	// the materialized path asynchronously, and backendSyncEnabled() gates the
	// backend session on the file's existence (no empty sessions). It runs
	// until the daemon shuts down (parent-PID driven); shutdown() cancels it
	// before the final sync.
	if d.providerName == provider.NameOpencode {
		// Parent context for child collectors. Cancelled by
		// stopChildCollectors in shutdown(); also tears down on Run's ctx
		// cancellation through the derived chain.
		d.childCollectorBase, d.childCollectorCancel = context.WithCancel(ctx)

		collectorCtx, cancel := context.WithCancel(ctx)
		d.collectorCancel = cancel
		d.collectorDone = make(chan struct{})
		collector := provider.NewOpenCodeCollector(
			d.dbReader, d.externalID, d.transcriptPath, d.syncInterval)
		go func() {
			defer close(d.collectorDone)
			if err := collector.Run(collectorCtx); err != nil && !errors.Is(err, context.Canceled) {
				logger.Warn("OpenCode collector exited: %v", err)
			}
		}()
	}

	// Log panics before crashing. We skip final sync since the program is in an
	// undefined state, but we do delete the state file to avoid blocking future
	// daemon spawns. We log the panic since this CLI runs on many local machines
	// and we need the logs for debugging.
	defer func() {
		if r := recover(); r != nil {
			logger.Error("Daemon panic: %v", r)
			if d.state != nil {
				d.state.Delete()
			}
			panic(r)
		}
	}()

	if d.parentPID > 0 {
		logger.Info("Daemon running: pid=%d parent_pid=%d", os.Getpid(), d.parentPID)
		// CF-549 R6: parent-PID monitoring runs in its own goroutine so a
		// hung SyncAll cannot delay shutdown after parent death. The
		// monitor closes parentDeathCh on detection; the main loop drains
		// it and triggers shutdown with the "parent process exited" reason.
		// Derive a cancellable subcontext + defer cancel so the goroutine
		// exits on every Run() return path (sigCh, parentDeathCh, etc.),
		// not just when the caller's ctx happens to cancel.
		monitorCtx, monitorCancel := context.WithCancel(ctx)
		defer monitorCancel()
		go d.monitorParent(monitorCtx)
	} else {
		logger.Info("Daemon running: pid=%d (no parent monitoring)", os.Getpid())
	}

	// Main loop with jittered interval to avoid thundering herd.
	// First iteration fires immediately (0 duration), then uses normal interval.
	firstSync := true
	for {
		var delay time.Duration
		if firstSync {
			delay = 0
			firstSync = false
		} else {
			delay = d.syncInterval
			if d.syncJitter > 0 {
				delay += time.Duration(rand.Int63n(int64(d.syncJitter)))
			}
		}
		timer := time.NewTimer(delay)

		select {
		case <-ctx.Done():
			timer.Stop()
			return d.shutdown("context cancelled")

		case sig := <-sigCh:
			timer.Stop()
			return d.shutdown(fmt.Sprintf("signal %v", sig))

		case <-d.parentDeathCh:
			// CF-549 R6: monitorParent goroutine detected parent exit.
			// Inline check inside `case <-timer.C` was removed so a hung
			// SyncAll cannot delay this shutdown.
			timer.Stop()
			return d.shutdown("parent process exited")

		case <-timer.C:
			// `confab disable` / `uninstall` set the flag: exit without
			// uploading anything more (no final sync either).
			if d.syncDisabled() {
				return d.shutdownSyncDisabled()
			}

			// For OpenCode, the collector materializes the transcript file
			// asynchronously. Stay lifecycle-only — monitor the parent but
			// never contact the backend — until at least one complete
			// message exists, so we don't create empty backend sessions.
			if !d.backendSyncEnabled() {
				continue
			}

			// If not initialized yet, try to connect to backend
			if d.engine == nil || !d.engine.IsInitialized() {
				if err := d.tryInit(); err != nil {
					logger.Warn("Backend init failed (will retry): %v", err)
					if errors.Is(err, http.ErrUnauthorized) {
						d.resetEngineOnAuthFailure()
					}
					continue
				}
			}

			// Sync
			if chunks, err := d.engine.SyncAll(); err != nil {
				logger.Warn("Sync cycle had errors: %v", err)
				if errors.Is(err, http.ErrUnauthorized) {
					d.resetEngineOnAuthFailure()
				}
				// Track consecutive 404 errors for session deletion detection.
				// Stop after maxConsecutiveNotFound to avoid infinite retries.
				if errors.Is(err, http.ErrSessionNotFound) {
					d.consecutiveNotFound++
					logger.Warn("Session not found (404): count=%d/%d", d.consecutiveNotFound, maxConsecutiveNotFound)
					if d.consecutiveNotFound >= maxConsecutiveNotFound {
						return d.shutdown("session deleted from backend")
					}
				} else {
					d.consecutiveNotFound = 0
				}
			} else {
				d.consecutiveNotFound = 0
				if chunks > 0 {
					logger.Debug("Sync cycle complete: chunks=%d", chunks)
				}
			}
		}
	}
}

// waitForTranscript waits for the transcript file to exist before proceeding.
// For fresh sessions, Claude Code may not have written the transcript yet.
// For OpenCode, Run calls this before deriving the materialized path, so the
// empty transcriptPath means there is no file to watch yet — returns
// immediately; the SQLite-backed collector will materialize the file on its
// own poll cycle.
func (d *Daemon) waitForTranscript(ctx context.Context, sigCh chan os.Signal) error {
	if d.transcriptPath == "" {
		logger.Info("Skipping transcript wait (OpenCode mode; collector will materialize)")
		return nil
	}
	// Check if file already exists
	if _, err := os.Stat(d.transcriptPath); err == nil {
		return nil
	}

	logger.Info("Waiting for transcript file to appear...")

	ticker := time.NewTicker(initialWaitPollInterval)
	defer ticker.Stop()

	timeout := time.After(initialWaitTimeout)

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("context cancelled while waiting for transcript")
		case sig := <-sigCh:
			return fmt.Errorf("received signal %v while waiting for transcript", sig)
		case <-timeout:
			return fmt.Errorf("timeout waiting for transcript file after %v", initialWaitTimeout)
		case <-ticker.C:
			if _, err := os.Stat(d.transcriptPath); err == nil {
				logger.Info("Transcript file appeared")
				return nil
			}
		}
	}
}

// backendSyncEnabled reports whether this daemon has a data source to sync.
// Claude/Codex always have a transcript path. OpenCode's path is the
// materialized JSONL the collector writes; we wait for that file to exist
// (i.e. for at least one complete message to land) before contacting the
// backend, so we never create an empty backend session.
func (d *Daemon) backendSyncEnabled() bool {
	if d.transcriptPath == "" {
		return false
	}
	if d.providerName == provider.NameOpencode {
		_, err := os.Stat(d.transcriptPath)
		return err == nil
	}
	return true
}

// openCodeMaterializedPath is where the OpenCode collector writes a session's
// assembled {info, parts} JSONL. It doubles as the daemon's transcriptPath, so
// the ordinary file-based sync pipeline uploads it; the backend file_name is
// its base ("messages.jsonl"), unique within the session.
func openCodeMaterializedPath(externalID string) (string, error) {
	return confabpath.Subpath("opencode", externalID, "messages.jsonl")
}

// binding resolves the backend binding for this daemon's (provider, config
// dir) via the single provider.BindingFor chokepoint, so an empty d.configDir
// collapses to the default binding (top-level config).
func (d *Daemon) binding() config.Binding {
	p, err := provider.Get(d.providerName)
	if err != nil {
		return config.Binding{Provider: d.providerName, Dir: d.configDir}
	}
	return provider.BindingFor(p, d.configDir)
}

// tryInit attempts to initialize the sync engine and session with the backend.
// Auth is checked here lazily, not at daemon startup.
func (d *Daemon) tryInit() error {
	// Create engine if not already created
	if d.engine == nil {
		engineCfg := pkgsync.EngineConfig{
			Provider:       d.providerName,
			ExternalID:     d.externalID,
			TranscriptPath: d.transcriptPath,
			CWD:            d.cwd,
			Model:          d.model,
		}

		// Get authenticated config lazily, only when we need to talk to backend.
		// Resolve the per-(provider, dir) binding so a custom config dir syncs
		// to its own backend (kata hpec). A missing binding (ErrNoBinding) is
		// surfaced as not-authenticated: the daemon retries and never falls
		// back to the default backend (leak-free policy).
		cfg, cfgErr := config.EnsureAuthenticatedFor(d.binding())
		if cfgErr != nil {
			return fmt.Errorf("not authenticated: %w", cfgErr)
		}
		engine, err := pkgsync.New(cfg, engineCfg)
		if err != nil {
			return fmt.Errorf("failed to create sync engine: %w", err)
		}
		d.engine = engine

		// CF-538: wrap the engine's tracker so OpenCode's DiscoverDescendants
		// drives per-child collector spawn (and capability gating) through
		// the same provider seam Codex uses. Set once per engine — a reset
		// (auth failure) creates a fresh engine, which gets a fresh wrapper.
		if d.providerName == provider.NameOpencode {
			reg := newOpencodeRegistrar(engine.Tracker(), engine, d)
			engine.SetDescendantRegistrar(reg)
		}
	}

	// Initialize the session with backend
	if err := d.engine.Init(); err != nil {
		return err
	}

	// Update session context now that we have the backend session ID
	logger.SetSession(d.externalID, d.engine.SessionID())

	// Persist the Confabulous Code session ID so other hooks (e.g., PreToolUse)
	// can access it
	if d.state != nil {
		d.state.ConfabSessionID = d.engine.SessionID()
		if err := d.state.Save(); err != nil {
			logger.Warn("Failed to save Confab session ID to state: %v", err)
		}
	}

	return nil
}

// resetEngineOnAuthFailure clears the sync engine to force a config re-read
// on the next cycle. The user may have re-authenticated with a new API key.
func (d *Daemon) resetEngineOnAuthFailure() {
	logger.Info("Auth failed, will re-read config on next cycle")
	d.engine = nil
}

// isSyncDisabled reads the global sync_disabled flag, treating a read error
// as enabled. A package var so tests can observe when the daemon checks it.
var isSyncDisabled = config.SyncDisabledLenient

// syncDisabled reports whether `confab disable` / `uninstall` turned sync off.
func (d *Daemon) syncDisabled() bool {
	disabled := isSyncDisabled()
	if disabled {
		logger.Info("Sync is disabled (confab disable); exiting without uploading")
	}
	return disabled
}

// shutdownSyncDisabled exits because sync is disabled: the normal cleanup,
// without the final sync.
func (d *Daemon) shutdownSyncDisabled() error {
	d.skipFinalSync = true
	return d.shutdown("sync disabled")
}

// shutdown performs final sync and cleanup
func (d *Daemon) shutdown(reason string) error {
	logger.Info("Daemon shutting down: reason=%s", reason)

	// Stop the OpenCode collectors (root + every CF-538 descendant) and wait
	// for them to exit before the final sync, so no append races the final
	// read (which would drop the last materialized message). Each collector
	// does a final SQLite reconcile on cancel, so this returns promptly; the
	// single 2s ceiling covers them all.
	//
	// Children run under childCollectorBase, which stopChildCollectors
	// cancels; it also marks collectors stopped, so a child first discovered
	// by the final sync below is materialized once, synchronously, instead of
	// getting a goroutine nobody waits for (kata tfq0). The root collector is
	// cancelled separately because it was spawned before the children pool.
	if d.collectorCancel != nil {
		d.collectorCancel()
	}
	var childDones []chan struct{}
	if d.childCollectorCancel != nil {
		childDones = d.stopChildCollectors()
	}
	if d.collectorCancel != nil || len(childDones) > 0 {
		waitForCollectors(d.collectorDone, childDones, collectorShutdownTimeout)
	}

	// Read inbox events (e.g., SessionEnd payload from sync stop)
	// We need to extract the session_end event to send to backend after final sync
	events := d.readInboxEvents()
	var sessionEndEvent *inboxEvent
	for _, event := range events {
		logger.Info("Processing inbox event: type=%s", event.Type)
		if event.Type == "session_end" && event.HookInput != nil {
			logger.Debug("SessionEnd event: reason=%s", event.HookInput.Reason)
			sessionEndEvent = &event
		}
	}

	// Final sync with timeout - if backend is slow/unresponsive, don't hang forever.
	// Skipped when exiting because sync is disabled (kata 2n1f).
	if !d.skipFinalSync && d.engine != nil && d.engine.IsInitialized() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					logger.Error("Panic during final sync: %v", r)
				}
			}()

			logger.Info("Performing final sync...")
			if chunks, err := d.engine.SyncAll(); err != nil {
				logger.Error("Final sync had errors: %v", err)
			} else if chunks > 0 {
				logger.Info("Final sync complete: chunks=%d", chunks)
			} else {
				logger.Info("Final sync complete: already up to date")
			}

			// Log final stats
			stats := d.engine.GetSyncStats()
			for file, lines := range stats {
				logger.Info("Final state: file=%s lines_synced=%d", file, lines)
			}
			for _, file := range d.engine.UnmatchedBackendFiles() {
				logger.Info("Final state: file=%s not found locally", file)
			}

			// Send session_end event to backend (after final sync completes)
			if sessionEndEvent != nil {
				if err := d.engine.SendSessionEnd(sessionEndEvent.HookInput, sessionEndEvent.Timestamp); err != nil {
					logger.Error("Failed to send session_end event: %v", err)
					// Don't fail shutdown for this - the sync already completed
				}
			}
		}()

		select {
		case <-done:
			// Sync completed normally
		case <-time.After(shutdownTimeout):
			logger.Warn("Shutdown timed out after %v, skipping final sync", shutdownTimeout)
		}
	}

	// Clean up state and inbox files
	if d.state != nil {
		if err := d.state.DeleteWithInbox(); err != nil {
			logger.Warn("Failed to delete state/inbox files: %v", err)
		}
	}

	logger.Info("Daemon stopped")
	return nil
}

// inboxEvent is one line of the daemon's inbox JSONL file, written by the
// session-end hook before it signals the daemon and read at shutdown. The
// tags are a cross-binary wire contract (an older or newer binary may be on
// the other end after an auto-update); see provider.SessionEndEvent.
type inboxEvent struct {
	Type      string                    `json:"type"`                 // Event type: "session_end"
	Timestamp time.Time                 `json:"timestamp"`            // When the event was written
	HookInput *provider.SessionEndEvent `json:"hook_input,omitempty"` // The session_end payload
}

// readInboxEvents reads all events from the inbox file
func (d *Daemon) readInboxEvents() []inboxEvent {
	if d.state == nil || d.state.InboxPath == "" {
		return nil
	}

	f, err := os.Open(d.state.InboxPath)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Warn("Failed to open inbox file: %v", err)
		}
		return nil
	}
	defer f.Close()

	var events []inboxEvent
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var event inboxEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			logger.Warn("Failed to parse inbox event: %v", err)
			continue
		}
		events = append(events, event)
	}

	if err := scanner.Err(); err != nil {
		logger.Warn("Error reading inbox file: %v", err)
	}

	return events
}

// StopDaemonForProvider sends SIGTERM to a running daemon by provider and
// external ID. If ev is non-nil, it first writes a session_end event to the
// daemon's inbox, which the daemon forwards to the backend after its final
// sync.
func StopDaemonForProvider(providerName, externalID string, ev *provider.SessionEndEvent) error {
	state, err := LoadStateForProvider(providerName, externalID)
	if err != nil {
		return fmt.Errorf("failed to load state: %w", err)
	}
	if state == nil {
		return fmt.Errorf("no daemon found for session %s", externalID)
	}

	if !state.IsDaemonRunning() {
		// Clean up stale state file
		state.Delete()
		return fmt.Errorf("daemon not running (stale state cleaned up)")
	}

	// Write event to inbox before signaling (daemon reads on shutdown)
	if ev != nil && state.InboxPath != "" {
		if err := writeInboxEvent(state.InboxPath, "session_end", ev); err != nil {
			logger.Warn("Failed to write inbox event: %v", err)
			// Continue anyway - daemon can still do final sync without the event
		}
	}

	return signalDaemon(state, syscall.SIGTERM)
}

// signalDaemon sends sig to the daemon process recorded in state.
func signalDaemon(state *State, sig syscall.Signal) error {
	process, err := os.FindProcess(state.PID)
	if err != nil {
		return fmt.Errorf("failed to find process: %w", err)
	}
	if err := process.Signal(sig); err != nil {
		return fmt.Errorf("failed to send %v: %w", sig, err)
	}
	logger.Info("Sent %v to daemon: pid=%d", sig, state.PID)
	return nil
}

// writeInboxEvent appends an event to the inbox JSONL file
func writeInboxEvent(inboxPath string, eventType string, ev *provider.SessionEndEvent) error {
	event := inboxEvent{
		Type:      eventType,
		Timestamp: time.Now(),
		HookInput: ev,
	}

	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal event: %w", err)
	}

	// Append to file (create if doesn't exist)
	f, err := os.OpenFile(inboxPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("failed to open inbox file: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("failed to write event: %w", err)
	}

	return nil
}
