package cmd

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/redactor"
)

// newTestKeyRedactor returns a redactor with only an sk-<10 alnum> pattern.
func newTestKeyRedactor(t *testing.T) *redactor.Redactor {
	t.Helper()
	useDefaults := false
	r, err := redactor.NewFromConfig(&config.RedactionConfig{
		Enabled:            true,
		UseDefaultPatterns: &useDefaults,
		Patterns:           []config.RedactionPattern{{Name: "API Key", Pattern: `sk-[A-Za-z0-9]{10}`, Type: "api_key"}},
	})
	if err != nil {
		t.Fatalf("NewFromConfig: %v", err)
	}
	return r
}

func redactString(t *testing.T, in string) string {
	t.Helper()
	var out bytes.Buffer
	if err := redactJSONLStream(newTestKeyRedactor(t), strings.NewReader(in), &out); err != nil {
		t.Fatalf("redactJSONLStream: %v", err)
	}
	return out.String()
}

// Spec: each line goes through RedactJSONLine and keeps its own line ending:
// a trailing newline stays, a missing one is not added, CRLF stays CRLF, and
// empty lines stay empty.
func TestRedactJSONLStream_PreservesLineStructure(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"trailing newline kept",
			"{\"a\":\"sk-1234567890\"}\n",
			"{\"a\":\"[REDACTED:API_KEY]\"}\n"},
		{"no trailing newline added",
			"{\"a\":\"sk-1234567890\"}\n{\"b\":\"sk-abcdefghij\"}",
			"{\"a\":\"[REDACTED:API_KEY]\"}\n{\"b\":\"[REDACTED:API_KEY]\"}"},
		{"CRLF kept",
			"{\"a\":\"sk-1234567890\"}\r\n{\"b\":\"x\"}\r\n",
			"{\"a\":\"[REDACTED:API_KEY]\"}\r\n{\"b\":\"x\"}\r\n"},
		{"empty lines kept",
			"{\"a\":\"test\"}\n\n{\"b\":\"sk-1234567890\"}\n",
			"{\"a\":\"test\"}\n\n{\"b\":\"[REDACTED:API_KEY]\"}\n"},
		{"empty input", "", ""},
		{"whitespace-only line passes through", "   \n", "   \n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := redactString(t, tt.in); got != tt.want {
				t.Errorf("redactJSONLStream(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// Spec: a line that isn't JSON falls back to text redaction, and its
// neighbours are still parsed as JSON.
func TestRedactJSONLStream_InvalidJSONLineUsesTextRedaction(t *testing.T) {
	in := "{\"key\":\"sk-1234567890\"}\nnot json sk-abcdefghij\n{\"other\":\"sk-0987654321\"}\n"
	want := "{\"key\":\"[REDACTED:API_KEY]\"}\nnot json [REDACTED:API_KEY]\n{\"other\":\"[REDACTED:API_KEY]\"}\n"
	if got := redactString(t, in); got != want {
		t.Errorf("redactJSONLStream() = %q, want %q", got, want)
	}
}

// Spec: there is no line-length cap. A line over 10 MB is redacted in full,
// not truncated, and the lines after it are still processed.
func TestRedactJSONLStream_LineOver10MBIsNotTruncated(t *testing.T) {
	filler := strings.Repeat("x", 11<<20)
	in := `{"big":"` + filler + ` sk-1234567890"}` + "\n" + `{"next":"sk-abcdefghij"}` + "\n"
	want := `{"big":"` + filler + ` [REDACTED:API_KEY]"}` + "\n" + `{"next":"[REDACTED:API_KEY]"}` + "\n"
	got := redactString(t, in)
	if got != want {
		t.Errorf("redactJSONLStream(11 MB line): got %d bytes, want %d; the long line or the one after it was truncated or left unredacted", len(got), len(want))
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

// Spec: a read or write error is returned, not swallowed.
func TestRedactJSONLStream_ReturnsIOErrors(t *testing.T) {
	r := newTestKeyRedactor(t)
	readErr := errors.New("disk gone")
	if err := redactJSONLStream(r, io.MultiReader(strings.NewReader("{}\n"), failingReader{readErr}), io.Discard); !errors.Is(err, readErr) {
		t.Errorf("read failure: err = %v, want %v", err, readErr)
	}
	writeErr := errors.New("pipe closed")
	if err := redactJSONLStream(r, strings.NewReader("{}\n"), failingWriter{writeErr}); !errors.Is(err, writeErr) {
		t.Errorf("write failure: err = %v, want %v", err, writeErr)
	}
}

// Spec: the command redacts the file named on the command line and prints it
// to stdout with its line structure intact.
func TestRedactionTestCmd_RedactsFileToStdout(t *testing.T) {
	useDefaults := false
	seedConfig(t, config.UploadConfig{Redaction: &config.RedactionConfig{
		UseDefaultPatterns: &useDefaults,
		Patterns:           []config.RedactionPattern{{Name: "API Key", Pattern: `sk-[A-Za-z0-9]{10}`, Type: "api_key"}},
	}})
	path := filepath.Join(t.TempDir(), "in.jsonl")
	if err := os.WriteFile(path, []byte("{\"a\":\"sk-1234567890\"}\r\n{\"b\":1}"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	redactionTestCmd.SetOut(&out)
	t.Cleanup(func() { redactionTestCmd.SetOut(nil) })
	if err := redactionTestCmd.RunE(redactionTestCmd, []string{path}); err != nil {
		t.Fatalf("RunE: %v", err)
	}
	if want := "{\"a\":\"[REDACTED:API_KEY]\"}\r\n{\"b\":1}"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
}

// Spec: a missing input file is an error naming the read failure.
func TestRedactionTestCmd_MissingFile(t *testing.T) {
	seedConfig(t, config.UploadConfig{Redaction: &config.RedactionConfig{}})
	err := redactionTestCmd.RunE(redactionTestCmd, []string{filepath.Join(t.TempDir(), "nope.jsonl")})
	if err == nil || !strings.Contains(err.Error(), "failed to read file") {
		t.Errorf("RunE(missing file) error = %v, want a 'failed to read file' error", err)
	}
}
