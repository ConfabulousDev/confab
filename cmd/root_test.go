package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// setRootOutput points rootCmd's cobra output (usage, help) at w and, on
// cleanup, clears it back to cobra's default (the process's stdout/stderr at
// call time) so later tests don't inherit a stale writer. A nil w selects the
// default right away.
func setRootOutput(t *testing.T, w io.Writer) {
	t.Helper()
	rootCmd.SetOut(w)
	rootCmd.SetErr(w)
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
}

// runCapturingStderr drives run with the process's (captured) stderr, so both
// cobra's own output (usage) and run's error line land in one stream.
func runCapturingStderr(t *testing.T, args []string) (code int, stderr string) {
	t.Helper()
	setRootOutput(t, nil)
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			code = run(args, os.Stderr)
		})
	})
	return code, stderr
}

// errorLines returns the stderr lines that start with the "Error:" prefix.
func errorLines(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "Error:") {
			lines = append(lines, line)
		}
	}
	return lines
}

// A missing required flag must print its message exactly once, as one
// "Error: " line after the usage block, and exit 1 (kata 408z).
func TestRootRun_MissingFlagPrintsErrorOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	code, stderr := runCapturingStderr(t, []string{"list"})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	const msg = `required flag(s) "provider" not set`
	if n := strings.Count(stderr, msg); n != 1 {
		t.Errorf("error message must print exactly once, printed %d times:\n%s", n, stderr)
	}
	want := "Error: " + msg
	if got := errorLines(stderr); len(got) != 1 || got[0] != want {
		t.Errorf("Error: lines = %q, want %q", got, want)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Errorf("a flag error must still show usage:\n%s", stderr)
	}
}

// An unknown command must print its message exactly once with the "Error: "
// prefix and exit 1.
func TestRootRun_UnknownCommandPrintsErrorOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	code, stderr := runCapturingStderr(t, []string{"no-such-command"})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if n := strings.Count(stderr, `unknown command "no-such-command"`); n != 1 {
		t.Errorf("error message must print exactly once, printed %d times:\n%s", n, stderr)
	}
	if got := errorLines(stderr); len(got) != 1 {
		t.Errorf("want exactly one Error: line, got %q", got)
	}
}

// A runtime failure inside RunE (save's aggregate failure) must print one
// "Error: " line and no usage dump.
func TestRootRun_SaveRuntimeFailurePrintsOneErrorLineWithoutUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	tmpDir, sessionID, _ := setupSaveTestEnv(t, server.URL)
	t.Setenv("HOME", tmpDir)
	t.Cleanup(func() {
		// Undo the parsed --provider so later rootCmd tests see it unset.
		f := saveCmd.Flags().Lookup("provider")
		_ = f.Value.Set("")
		f.Changed = false
	})

	code, stderr := runCapturingStderr(t, []string{"save", "--provider", "claude-code", sessionID})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	const msg = "1 of 1 session(s) failed to save"
	if n := strings.Count(stderr, msg); n != 1 {
		t.Errorf("aggregate failure must print exactly once, printed %d times:\n%s", n, stderr)
	}
	if !strings.Contains(stderr, "Error: "+msg) {
		t.Errorf("aggregate failure must carry the %q prefix:\n%s", "Error: ", stderr)
	}
	if strings.Contains(stderr, "Usage:") {
		t.Errorf("a runtime save failure must not print usage:\n%s", stderr)
	}
}

// A successful command must exit 0 and print nothing to stderr.
func TestRootRun_SuccessReturnsZero(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	code, stderr := runCapturingStderr(t, []string{"version"})

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if stderr != "" {
		t.Errorf("a successful command must not write to stderr, got %q", stderr)
	}
}
