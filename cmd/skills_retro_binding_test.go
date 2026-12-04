// ABOUTME: End-to-end test that the installed /retro stub routes `confab retro` to the
// ABOUTME: backend bound to the stub's own config dir (kata jpdh), via a real shell tokenizer.
package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/pathcanon"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// retroCountingBackend serves the retro response and counts requests that
// name the session.
type retroCountingBackend struct {
	sessionID string
	hits      atomic.Int32
}

func (b *retroCountingBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.URL.Path, b.sessionID) {
		b.hits.Add(1)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"metadata":   map[string]any{"session_id": b.sessionID, "external_id": "ext-1"},
		"transcript": "<transcript/>",
	})
}

// shellWords tokenizes a command line's arguments exactly as sh would, so the
// test exercises the rendered quoting rather than a hand-rolled parser.
func shellWords(t *testing.T, args string) []string {
	t.Helper()
	cmd := exec.Command("sh", "-c", `printf '%s\000' `+args)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("sh tokenize %q: %v", args, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

// commandArgs returns the text after prefix on the single line of text that
// starts with it.
func commandArgs(t *testing.T, text, prefix string) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			found = append(found, rest)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one line starting %q, found %d in:\n%s", prefix, len(found), text)
	}
	return found[0]
}

// runInstalledRetroStub follows the /retro stub installed by p exactly as the
// agent would: run the stub's `confab skills show` command, then the
// payload's `confab retro` command for sessionID. It also parses the payload's
// `confab session download` command and checks it targets the same binding.
func runInstalledRetroStub(t *testing.T, p provider.Provider, sessionID string) {
	t.Helper()
	if err := provider.InstallSkills(p); err != nil {
		t.Fatalf("InstallSkills: %v", err)
	}
	stateDir, err := p.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	stub, err := os.ReadFile(config.SkillPath(stateDir, "retro"))
	if err != nil {
		t.Fatalf("read stub: %v", err)
	}

	origProvider, origConfigDir := skillsProviderName, skillsShowConfigDir
	t.Cleanup(func() { skillsProviderName, skillsShowConfigDir = origProvider, origConfigDir })
	if err := skillsShowCmd.ParseFlags(shellWords(t, commandArgs(t, string(stub), "confab skills show "))); err != nil {
		t.Fatalf("parse skills show flags: %v", err)
	}
	var payload bytes.Buffer
	skillsShowCmd.SetOut(&payload)
	t.Cleanup(func() { skillsShowCmd.SetOut(nil) })
	if err := skillsShowCmd.RunE(skillsShowCmd, skillsShowCmd.Flags().Args()); err != nil {
		t.Fatalf("skills show: %v", err)
	}

	origRetroProvider, origRetroConfigDir, origRetroOutputDir := retroProviderName, retroConfigDir, retroOutputDir
	t.Cleanup(func() {
		retroProviderName, retroConfigDir, retroOutputDir = origRetroProvider, origRetroConfigDir, origRetroOutputDir
	})
	retroLine := strings.ReplaceAll(commandArgs(t, payload.String(), "confab retro "), "<session-id>", sessionID)
	if err := retroCmd.ParseFlags(shellWords(t, retroLine)); err != nil {
		t.Fatalf("parse retro flags: %v", err)
	}
	args := retroCmd.Flags().Args()
	if len(args) != 1 || args[0] != sessionID {
		t.Fatalf("retro positional args = %q, want [%s]", args, sessionID)
	}
	t.Setenv("TMPDIR", t.TempDir())
	captureStderr(t, func() {
		if err := runRetro(args[0], retroOutputDir); err != nil {
			t.Errorf("confab retro %s: %v", retroLine, err)
		}
	})

	// The on-demand raw download must target the same binding as retro.
	origSessionProvider, origSessionConfigDir, origDownloadDir := sessionProviderName, sessionConfigDir, sessionDownloadOutputDir
	t.Cleanup(func() {
		sessionProviderName, sessionConfigDir, sessionDownloadOutputDir = origSessionProvider, origSessionConfigDir, origDownloadDir
	})
	downloadLine := strings.NewReplacer("<session-id>", sessionID, "<retro-dir>", t.TempDir()).
		Replace(commandArgs(t, payload.String(), "confab session download "))
	if err := sessionDownloadCmd.ParseFlags(shellWords(t, downloadLine)); err != nil {
		t.Fatalf("parse session download flags: %v", err)
	}
	if sessionProviderName != retroProviderName || sessionConfigDir != retroConfigDir {
		t.Errorf("session download targets (%q, %q), want retro's (%q, %q)",
			sessionProviderName, sessionConfigDir, retroProviderName, retroConfigDir)
	}
	if dlArgs := sessionDownloadCmd.Flags().Args(); len(dlArgs) != 1 || dlArgs[0] != sessionID {
		t.Errorf("session download positional args = %q, want [%s]", dlArgs, sessionID)
	}
}

// TestRetroStubRoutesToItsConfigDirBackend (kata jpdh): the stub installed into
// a bound custom Claude dir fetches from that dir's backend, and the default
// dir's stub from the default backend. The custom dir contains a space and a
// single quote to prove the rendered quoting survives a real shell.
func TestRetroStubRoutesToItsConfigDirBackend(t *testing.T) {
	setupSkillsCommandEnv(t)
	const sessionID = "sess-jpdh"
	defaultBackend := &retroCountingBackend{sessionID: sessionID}
	defaultSrv := httptest.NewServer(defaultBackend)
	defer defaultSrv.Close()
	boundBackend := &retroCountingBackend{sessionID: sessionID}
	boundSrv := httptest.NewServer(boundBackend)
	defer boundSrv.Close()

	customDir := filepath.Join(t.TempDir(), "custom claude's dir")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seedConfig(t, config.UploadConfig{
		BackendURL: defaultSrv.URL,
		APIKey:     "cfb_default_11111111111",
		Bindings: map[string]map[string]config.BindingCreds{
			provider.NameClaudeCode: {
				pathcanon.CanonicalDir(customDir): {BackendURL: boundSrv.URL, APIKey: "cfb_bound_222222222222"},
			},
		},
	})

	custom, err := provider.GetWithDir(provider.NameClaudeCode, customDir)
	if err != nil {
		t.Fatal(err)
	}
	runInstalledRetroStub(t, custom, sessionID)
	if got := boundBackend.hits.Load(); got != 1 {
		t.Errorf("custom-dir stub: bound backend hits = %d, want 1", got)
	}
	if got := defaultBackend.hits.Load(); got != 0 {
		t.Errorf("custom-dir stub must not reach the default backend; hits = %d", got)
	}

	def, err := provider.Get(provider.NameClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	runInstalledRetroStub(t, def, sessionID)
	if got := defaultBackend.hits.Load(); got != 1 {
		t.Errorf("default-dir stub: default backend hits = %d, want 1", got)
	}
	if got := boundBackend.hits.Load(); got != 1 {
		t.Errorf("default-dir stub must not reach the bound backend; bound hits = %d, want still 1", got)
	}
}
