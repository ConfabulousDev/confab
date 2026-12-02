package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/spf13/cobra"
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

	code, stderr := runCapturingStderr(t, []string{"save", "some-session-id"})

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

// `confab session get-summary` was removed (kata jvwq): it must fail as an
// unknown command rather than print the session help and exit 0.
func TestRootRun_SessionGetSummaryIsUnknownCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	code, stderr := runCapturingStderr(t, []string{"session", "get-summary", "uuid-123"})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if got := errorLines(stderr); len(got) != 1 || !strings.Contains(got[0], `unknown command "get-summary"`) {
		t.Errorf("Error: lines = %q, want one unknown-command error for get-summary", got)
	}
}

// A bare `confab session` still prints its help and succeeds.
func TestRootRun_BareSessionPrintsHelp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var buf strings.Builder
	setRootOutput(t, &buf)
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	code := run([]string{"session"}, &buf)
	out := buf.String()
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if !strings.Contains(out, "download") || !strings.Contains(out, "list-files") || strings.Contains(out, "get-summary") {
		t.Errorf("session help must list download and list-files and not get-summary:\n%s", out)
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

// A runtime failure in a retrieval command (an unknown session) must print one
// "Error: session not found" line and no usage dump, so the /retro skill's
// Bash call sees just the error (kata 3gjw).
func TestRootRun_RetrievalRuntimeFailurePrintsOneErrorLineWithoutUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Session not found"}`))
	}))
	defer server.Close()
	t.Cleanup(func() {
		// RunE sets SilenceUsage on the command; undo it so later rootCmd
		// tests (an arg error must still show usage) see the default.
		for _, c := range []*cobra.Command{retroCmd, sessionDownloadCmd, sessionListFilesCmd} {
			c.SilenceUsage = false
		}
	})

	for _, args := range [][]string{
		{"retro", "no-such-session"},
		{"session", "download", "no-such-session"},
		{"session", "list-files", "no-such-session"},
	} {
		t.Run(strings.Join(args[:len(args)-1], " "), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			autoUpdate := false
			seedConfig(t, config.UploadConfig{BackendURL: server.URL, APIKey: "test-key", AutoUpdate: &autoUpdate})

			code, stderr := runCapturingStderr(t, args)

			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if n := strings.Count(stderr, "session not found"); n != 1 {
				t.Errorf("error message must print exactly once, printed %d times:\n%s", n, stderr)
			}
			if got := errorLines(stderr); len(got) != 1 || got[0] != "Error: session not found" {
				t.Errorf("Error: lines = %q, want exactly %q", got, "Error: session not found")
			}
			if strings.Contains(stderr, "Usage:") {
				t.Errorf("a runtime retrieval failure must not print usage:\n%s", stderr)
			}
		})
	}
}

// An argument error in a retrieval command happens before RunE, so it must
// still show usage, with the message printed once (kata 3gjw boundary).
func TestRootRun_RetrievalArgErrorStillShowsUsage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	code, stderr := runCapturingStderr(t, []string{"retro"})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Errorf("an argument error must still show usage:\n%s", stderr)
	}
	if got := errorLines(stderr); len(got) != 1 {
		t.Errorf("want exactly one Error: line, got %q", got)
	}
}
