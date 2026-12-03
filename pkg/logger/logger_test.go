package logger

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestInit(t *testing.T) {
	// Reset singleton for test isolation
	ResetForTesting()
	defer ResetForTesting()

	// Set CONFAB_LOG_DIR to temp dir for test isolation
	tmpDir := t.TempDir()
	t.Setenv(LogDirEnv, tmpDir)

	// Init logger
	err := Init()
	if err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	// Verify log directory exists (it's the tmpDir itself now)
	if _, err := os.Stat(tmpDir); os.IsNotExist(err) {
		t.Errorf("Log directory not created: %s", tmpDir)
	}

	// Note: lumberjack creates the file lazily on first write
	// So we need to write something first
	if instance != nil {
		instance.Info("Test message")
	}

	// Verify log file was created after writing
	logFile := filepath.Join(tmpDir, logFileName)
	if _, err := os.Stat(logFile); os.IsNotExist(err) {
		t.Errorf("Log file not created: %s", logFile)
	}

	// Verify instance is set
	if instance == nil {
		t.Error("Logger instance is nil after Init()")
	}
}

func TestLogLevels(t *testing.T) {
	// Create temp file for logger
	tmpFile, err := os.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	logger := &Logger{
		file:   tmpFile,
		logger: log.New(tmpFile, "", 0),
		level:  INFO,
	}

	// Test logging at different levels
	tests := []struct {
		name      string
		logLevel  Level
		setLevel  Level
		logFunc   func(*Logger, string, ...interface{})
		shouldLog bool
	}{
		{"DEBUG below INFO", DEBUG, INFO, (*Logger).Debug, false},
		{"INFO at INFO", INFO, INFO, (*Logger).Info, true},
		{"WARN at INFO", WARN, INFO, (*Logger).Warn, true},
		{"ERROR at INFO", ERROR, INFO, (*Logger).Error, true},
		{"INFO below WARN", INFO, WARN, (*Logger).Info, false},
		{"WARN at WARN", WARN, WARN, (*Logger).Warn, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set logger level
			logger.SetLevel(tt.setLevel)

			// Clear file
			tmpFile.Truncate(0)
			tmpFile.Seek(0, 0)

			// Log message
			tt.logFunc(logger, "test message")

			// Read file content
			tmpFile.Sync()
			content, err := os.ReadFile(tmpFile.Name())
			if err != nil {
				t.Fatalf("Failed to read log file: %v", err)
			}

			logged := len(content) > 0

			if logged != tt.shouldLog {
				t.Errorf("Expected shouldLog=%v, but logged=%v. Content: %s", tt.shouldLog, logged, string(content))
			}
		})
	}
}

func TestLogFormat(t *testing.T) {
	// Create temp file for logger
	tmpFile, err := os.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	logger := &Logger{
		file:   tmpFile,
		logger: log.New(tmpFile, "", 0),
		level:  INFO,
	}

	// Log a message
	logger.Info("test message with %s", "args")

	// Read log file
	tmpFile.Sync()
	content, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		t.Fatalf("Failed to read log file: %v", err)
	}

	logLine := string(content)

	// Verify format: [timestamp] LEVEL: message
	if !strings.Contains(logLine, "INFO:") {
		t.Errorf("Log line missing level. Got: %s", logLine)
	}

	if !strings.Contains(logLine, "test message with args") {
		t.Errorf("Log line missing message. Got: %s", logLine)
	}

	// Verify timestamp format (YYYY-MM-DD HH:MM:SS)
	if !strings.Contains(logLine, time.Now().Format("2006-01-02")) {
		t.Errorf("Log line missing valid timestamp. Got: %s", logLine)
	}
}

func TestLevelString(t *testing.T) {
	tests := []struct {
		level Level
		want  string
	}{
		{DEBUG, "DEBUG"},
		{INFO, "INFO"},
		{WARN, "WARN"},
		{ERROR, "ERROR"},
		{Level(99), "UNKNOWN"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got := tt.level.String()
			if got != tt.want {
				t.Errorf("Level.String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConcurrentLogging(t *testing.T) {
	// Create temp file for logger
	tmpFile, err := os.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	logger := &Logger{
		file:   tmpFile,
		logger: log.New(tmpFile, "", 0),
		level:  INFO,
	}

	// Log from multiple goroutines concurrently
	const numGoroutines = 10
	const messagesPerGoroutine = 5

	var wg sync.WaitGroup
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < messagesPerGoroutine; j++ {
				logger.Info("goroutine %d message %d", id, j)
			}
		}(i)
	}

	wg.Wait()

	// Read log file and count lines
	tmpFile.Sync()
	content, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		t.Fatalf("Failed to read log file: %v", err)
	}

	lines := bytes.Count(content, []byte("\n"))
	expectedLines := numGoroutines * messagesPerGoroutine

	if lines != expectedLines {
		t.Errorf("Expected %d log lines, got %d", expectedLines, lines)
	}
}

func TestGet(t *testing.T) {
	// Reset singleton for test isolation
	ResetForTesting()
	defer ResetForTesting()

	// Set CONFAB_LOG_DIR to temp dir for test isolation
	tmpDir := t.TempDir()
	t.Setenv(LogDirEnv, tmpDir)

	// Get should initialize if needed
	logger := Get()
	if logger == nil {
		t.Error("Get() returned nil")
	}

	// Calling Get() again should return same instance
	logger2 := Get()
	if logger != logger2 {
		t.Error("Get() returned different instances")
	}
}

func TestSetSession(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	l := &Logger{
		file:   tmpFile,
		logger: log.New(tmpFile, "", 0),
		level:  INFO,
	}

	tests := []struct {
		name       string
		externalID string
		sessionID  string
		wantCtx    string
	}{
		{"both IDs", "abcdef1234567890", "sess1234567890ab", "[ext=abcdef12 sess=sess1234]"},
		{"external only", "abcdef1234567890", "", "[ext=abcdef12]"},
		{"session only", "", "sess1234567890ab", "[sess=sess1234]"},
		{"both empty", "", "", ""},
		{"short IDs", "abc", "def", "[ext=abc sess=def]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l.SetSession(tt.externalID, tt.sessionID)

			// Clear and write a log message
			tmpFile.Truncate(0)
			tmpFile.Seek(0, 0)
			l.Info("test")
			tmpFile.Sync()

			content, err := os.ReadFile(tmpFile.Name())
			if err != nil {
				t.Fatalf("Failed to read log: %v", err)
			}

			logLine := string(content)
			if tt.wantCtx != "" {
				if !strings.Contains(logLine, tt.wantCtx) {
					t.Errorf("Log line missing context %q. Got: %s", tt.wantCtx, logLine)
				}
			} else {
				// Should not contain any session context brackets
				if strings.Contains(logLine, "[ext=") || strings.Contains(logLine, "[sess=") {
					t.Errorf("Log line should have no session context. Got: %s", logLine)
				}
			}
		})
	}
}

func TestErrorPrint(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	l := &Logger{
		file:   tmpFile,
		logger: log.New(tmpFile, "", 0),
		level:  INFO,
	}

	// Capture stderr
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	l.ErrorPrint("visible error: %s", "details")
	w.Close()

	stderrBuf := make([]byte, 4096)
	n, _ := r.Read(stderrBuf)
	r.Close()
	os.Stderr = oldStderr

	// Should appear on stderr without timestamp prefix
	stderrOut := string(stderrBuf[:n])
	if !strings.Contains(stderrOut, "visible error: details") {
		t.Errorf("ErrorPrint should print to stderr. Got: %q", stderrOut)
	}

	// Should also appear in log file with full formatting
	tmpFile.Sync()
	content, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		t.Fatalf("Failed to read log: %v", err)
	}
	logLine := string(content)
	if !strings.Contains(logLine, "ERROR:") {
		t.Errorf("ErrorPrint should log at ERROR level. Got: %s", logLine)
	}
	if !strings.Contains(logLine, "visible error: details") {
		t.Errorf("ErrorPrint should log message. Got: %s", logLine)
	}
}

func TestClose(t *testing.T) {
	// Create temp file for logger
	tmpFile, err := os.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer os.Remove(tmpFile.Name())

	// Save current instance
	oldInstance := instance
	defer func() {
		instance = oldInstance
	}()

	instance = &Logger{
		file:   tmpFile,
		logger: log.New(tmpFile, "", 0),
	}

	// Close should not error
	err = Close()
	if err != nil {
		t.Errorf("Close() error = %v", err)
	}

	// Closing nil instance should not error
	instance = nil
	err = Close()
	if err != nil {
		t.Errorf("Close() with nil instance error = %v", err)
	}
}

// captureStderr redirects os.Stderr to a pipe until the test ends and returns
// a function that restores it and yields everything written so far.
func captureStderr(t *testing.T) func() string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	old := os.Stderr
	os.Stderr = w
	restored := false
	restore := func() string {
		if restored {
			return ""
		}
		restored = true
		os.Stderr = old
		w.Close()
		out, _ := io.ReadAll(r)
		r.Close()
		return string(out)
	}
	t.Cleanup(func() { restore() })
	return restore
}

func TestInitFailureFallsBackToStderrLogger(t *testing.T) {
	// The log directory's parent is a regular file, so MkdirAll fails
	// with ENOTDIR.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(LogDirEnv, filepath.Join(blocker, "sub"))
	ResetForTesting()
	t.Cleanup(ResetForTesting)
	restore := captureStderr(t)

	firstErr := Init()
	if firstErr == nil {
		t.Fatal("Init() must fail when the log directory cannot be created")
	}
	if secondErr := Init(); secondErr != firstErr {
		t.Errorf("a later Init() must return the original error %v, got %v", firstErr, secondErr)
	}

	l := Get()
	if l == nil {
		t.Fatal("Get() must return a non-nil logger after Init failure")
	}
	if Get() != l {
		t.Error("Get() must return the same fallback logger on every call")
	}

	Info("fallback-line %d", 42)
	out := restore()
	if got := strings.Count(out, "fallback-line 42"); got != 1 {
		t.Errorf("fallback logger must write each line to stderr exactly once, got %d in %q", got, out)
	}
	if !strings.Contains(out, "INFO:") {
		t.Errorf("fallback line must keep the standard format, got %q", out)
	}
}

func TestGetConcurrentFirstUseReturnsOneInstance(t *testing.T) {
	t.Setenv(LogDirEnv, t.TempDir())
	ResetForTesting()
	t.Cleanup(ResetForTesting)

	const n = 16
	start := make(chan struct{})
	got := make([]*Logger, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			Info("first use %d", i)
			got[i] = Get()
		}(i)
	}
	close(start)
	wg.Wait()

	for i, l := range got {
		if l == nil {
			t.Fatalf("goroutine %d: Get() returned nil", i)
		}
		if l != got[0] {
			t.Errorf("goroutine %d: Get() returned a different instance", i)
		}
	}
}
