// ABOUTME: Tests for list's provider-accurate output hints — the "confab save"
// ABOUTME: suggestion must name the actual provider for every provider, since
// ABOUTME: save requires --provider (z0rt, m9mb, ggmt).
package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/ConfabulousDev/confab/pkg/provider"
)

// TestPrintSessionTable_ProviderHint asserts the trailing "confab save" hint
// names the actual provider for every provider, claude-code included: save
// requires --provider, so a bare hint would fail when followed.
func TestPrintSessionTable_ProviderHint(t *testing.T) {
	sessions := []provider.SessionInfo{
		{SessionID: "aaaaaaaa-1111-1111-1111-111111111111", Summary: "x", ModTime: time.Now()},
	}

	cases := []struct {
		name     string
		p        provider.Provider
		wantLine string
	}{
		{"claude-code named", provider.ClaudeCode{}, "Use 'confab save --provider claude-code <id>' to upload."},
		{"codex named", provider.Codex{}, "Use 'confab save --provider codex <id>' to upload."},
		{"cursor named", provider.Cursor{}, "Use 'confab save --provider cursor <id>' to upload."},
		{"opencode named", provider.Opencode{}, "Use 'confab save --provider opencode <id>' to upload."},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(t, func() { printSessionTable(tc.p, sessions) })
			if !strings.Contains(out, tc.wantLine) {
				t.Errorf("output missing %q\ngot:\n%s", tc.wantLine, out)
			}
		})
	}
}
