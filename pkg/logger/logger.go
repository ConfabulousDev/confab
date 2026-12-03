package logger

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/confabpath"
	"gopkg.in/natefinch/lumberjack.v2"
)

const (
	// LogDirEnv is the environment variable to override the default log directory
	LogDirEnv   = "CONFAB_LOG_DIR"
	logFileName = "confab.log"
	maxSizeMB   = 1    // 1MB per file
	maxAgeDays  = 14   // Keep 2 weeks
	maxBackups  = 20   // Max old log files (safety limit)
	compressOld = true // Compress rotated logs
)

// Level represents the log level
type Level int

const (
	DEBUG Level = iota
	INFO
	WARN
	ERROR
)

func (l Level) String() string {
	switch l {
	case DEBUG:
		return "DEBUG"
	case INFO:
		return "INFO"
	case WARN:
		return "WARN"
	case ERROR:
		return "ERROR"
	default:
		return "UNKNOWN"
	}
}

// Logger manages logging to the log file (or to stderr when the file can't be set up)
type Logger struct {
	file       io.WriteCloser
	logger     *log.Logger
	level      Level
	mu         sync.Mutex
	sessionCtx string // Session context prefix (e.g., "session=abc123")
}

// instance and initErr are written only inside once.Do (and by
// ResetForTesting). Init and Get read them after once.Do, which gives the
// happens-before edge.
var (
	instance *Logger
	initErr  error
	once     sync.Once
)

// ResetForTesting resets the singleton state for tests.
// This allows tests to re-initialize the logger with different settings.
// Most tests don't need this - the auto-discard behavior handles isolation.
// Use this when testing logger initialization itself or verifying log output.
//
// It is not synchronised: call it only when no goroutine (including one left
// behind by an earlier test) can still be logging.
func ResetForTesting() {
	if instance != nil && instance.file != nil {
		instance.file.Close()
	}
	instance = nil
	initErr = nil
	once = sync.Once{}
}

// SetupForTesting wires the singleton logger to a fresh per-test temp
// directory so a test can observe what was actually emitted. Registers
// cleanup via t.Cleanup and returns the log directory; the canonical
// log file path is <dir>/confab.log.
//
// Use this whenever a test needs to assert log content. For tests that
// just need silence, no setup is required — the auto-discard sink in
// Init() handles them.
func SetupForTesting(t *testing.T) string {
	t.Helper()
	logDir := t.TempDir()
	t.Setenv(LogDirEnv, logDir)
	ResetForTesting()
	t.Cleanup(ResetForTesting)
	if err := Init(); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	return logDir
}

// Init initializes the logger (creates log directory and file). It runs once;
// every later call returns the first call's result.
//
// If the log file can't be set up, Init returns the error and the logger
// writes to stderr instead, so Get never returns nil.
//
// Test isolation: When running under `go test` (detected via testing.Testing()),
// if CONFAB_LOG_DIR is not explicitly set, logs are discarded to avoid polluting
// the real log file. Tests that need to verify log output should set CONFAB_LOG_DIR
// to a temp directory.
func Init() error {
	once.Do(func() {
		instance, initErr = build()
	})
	return initErr
}

// build creates the singleton logger. On error it returns a stderr logger
// alongside the error, never nil.
func build() (*Logger, error) {
	logDir := os.Getenv(LogDirEnv)

	// Auto-discard logs in tests unless explicitly configured
	if logDir == "" && testing.Testing() {
		return newLogger(nil, io.Discard), nil
	}

	if logDir == "" {
		dir, err := confabpath.Subpath("logs")
		if err != nil {
			return newLogger(nil, os.Stderr), err
		}
		logDir = dir
	}

	if err := os.MkdirAll(logDir, 0700); err != nil {
		return newLogger(nil, os.Stderr), fmt.Errorf("failed to create log directory: %w", err)
	}

	// Use lumberjack for automatic log rotation
	rotator := &lumberjack.Logger{
		Filename:   filepath.Join(logDir, logFileName),
		MaxSize:    maxSizeMB,   // megabytes
		MaxAge:     maxAgeDays,  // days
		MaxBackups: maxBackups,  // number of old files
		Compress:   compressOld, // compress old files
		LocalTime:  true,        // use local time for filenames
	}
	return newLogger(rotator, rotator), nil
}

// newLogger returns an INFO-level logger writing formatted lines to w.
// file is closed by Close; nil when w is not owned by the logger.
func newLogger(file io.WriteCloser, w io.Writer) *Logger {
	return &Logger{
		file:   file,
		logger: log.New(w, "", 0), // We'll format manually
		level:  INFO,
	}
}

// Get returns the logger instance, initializing it if needed. Never nil.
func Get() *Logger {
	_ = Init() // on failure instance is the stderr fallback
	return instance
}

// Close closes the log file
func Close() error {
	if instance != nil && instance.file != nil {
		return instance.file.Close()
	}
	return nil
}

// SetLevel sets the minimum log level
func (l *Logger) SetLevel(level Level) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.level = level
}

// setSessionContext sets a session context that will be included in all log lines.
// Pass empty string to clear the context.
func (l *Logger) setSessionContext(ctx string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sessionCtx = ctx
}

// SetSession sets session IDs that will be included in all log lines.
// externalID is the Claude Code session ID, sessionID is the Confabulous Code
// backend session ID. Either can be empty if not yet known.
func (l *Logger) SetSession(externalID, sessionID string) {
	var ctx string
	if externalID != "" && sessionID != "" {
		ctx = fmt.Sprintf("[ext=%s sess=%s]", shortID(externalID), shortID(sessionID))
	} else if externalID != "" {
		ctx = fmt.Sprintf("[ext=%s]", shortID(externalID))
	} else if sessionID != "" {
		ctx = fmt.Sprintf("[sess=%s]", shortID(sessionID))
	}
	l.setSessionContext(ctx)
}

// shortID returns first 8 chars of an ID for brevity in logs
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// log writes a log message at the specified level
func (l *Logger) log(level Level, format string, args ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if level < l.level {
		return
	}

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	message := fmt.Sprintf(format, args...)

	var logLine string
	if l.sessionCtx != "" {
		logLine = fmt.Sprintf("[%s] %s %s: %s\n", timestamp, l.sessionCtx, level, message)
	} else {
		logLine = fmt.Sprintf("[%s] %s: %s\n", timestamp, level, message)
	}

	l.logger.Print(logLine)
}

// Debug logs a debug message
func (l *Logger) Debug(format string, args ...interface{}) {
	l.log(DEBUG, format, args...)
}

// Info logs an info message
func (l *Logger) Info(format string, args ...interface{}) {
	l.log(INFO, format, args...)
}

// Warn logs a warning message
func (l *Logger) Warn(format string, args ...interface{}) {
	l.log(WARN, format, args...)
}

// Error logs an error message
func (l *Logger) Error(format string, args ...interface{}) {
	l.log(ERROR, format, args...)
}

// logAndPrint logs to file at the specified level AND prints a user-friendly message to stderr
func (l *Logger) logAndPrint(level Level, format string, args ...interface{}) {
	message := fmt.Sprintf(format, args...)

	// Always log to file with full formatting
	l.log(level, format, args...)

	// Print user-friendly message to stderr (no timestamp/level prefix)
	fmt.Fprintln(os.Stderr, message)
}

// ErrorPrint logs an error to file AND prints to stderr for user visibility
func (l *Logger) ErrorPrint(format string, args ...interface{}) {
	l.logAndPrint(ERROR, format, args...)
}

// Package-level convenience functions

// Debug logs a debug message (file only, not shown to user)
func Debug(format string, args ...interface{}) {
	Get().Debug(format, args...)
}

// Info logs an info message (file only, not shown to user)
func Info(format string, args ...interface{}) {
	Get().Info(format, args...)
}

// Warn logs a warning (file only, not shown to user)
func Warn(format string, args ...interface{}) {
	Get().Warn(format, args...)
}

// Error logs an error (file only, not shown to user)
func Error(format string, args ...interface{}) {
	Get().Error(format, args...)
}

// ErrorPrint logs an error AND prints to stderr for user visibility
func ErrorPrint(format string, args ...interface{}) {
	Get().ErrorPrint(format, args...)
}

// SetSession sets session IDs that will be included in all log lines
func SetSession(externalID, sessionID string) {
	Get().SetSession(externalID, sessionID)
}
