package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/logger"
)

// logFileContains reports whether the test logger's file in logDir contains
// needle. A log file that doesn't exist yet counts as not containing it.
func logFileContains(t *testing.T, logDir, needle string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(logDir, "confab.log"))
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	return strings.Contains(string(data), needle)
}

// Spec: applyLogLevel reads upload config's log_level and applies it, so a
// "debug" value lets a DEBUG line reach the log file.
func TestApplyLogLevel_ValidLevel(t *testing.T) {
	logDir := logger.SetupForTesting(t)
	seedConfig(t, config.UploadConfig{BackendURL: "https://example.test", LogLevel: "debug"})

	applyLogLevel()
	logger.Debug("probe-debug-line-xyz")

	if !logFileContains(t, logDir, "probe-debug-line-xyz") {
		t.Errorf("applyLogLevel(debug): DEBUG probe missing from log file; level was not set to DEBUG")
	}
}

// Spec: an invalid log_level logs a warning and leaves the default INFO level.
func TestApplyLogLevel_InvalidLevel(t *testing.T) {
	logDir := logger.SetupForTesting(t)
	seedConfig(t, config.UploadConfig{BackendURL: "https://example.test", LogLevel: "bogus"})

	applyLogLevel()
	logger.Debug("probe-debug-not-allowed")

	if logFileContains(t, logDir, "probe-debug-not-allowed") {
		t.Errorf("applyLogLevel(bogus): DEBUG probe appeared; level should stay at default INFO")
	}
	if !logFileContains(t, logDir, "Invalid log_level") {
		t.Errorf("applyLogLevel(bogus): expected a warning about the invalid log_level")
	}
}

// Spec: a missing config file is a no-op and the level stays at INFO.
func TestApplyLogLevel_MissingConfig(t *testing.T) {
	logDir := logger.SetupForTesting(t)
	t.Setenv("CONFAB_CONFIG_PATH", filepath.Join(t.TempDir(), "no-such-config.json"))

	applyLogLevel() // must not panic
	logger.Debug("probe-debug-no-config")

	if logFileContains(t, logDir, "probe-debug-no-config") {
		t.Errorf("applyLogLevel(missing): DEBUG probe present; a missing config must be a no-op")
	}
}
