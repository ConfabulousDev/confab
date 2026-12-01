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

// TestPrintListTable_ProviderHint asserts the trailing "confab save" hint
// names the provider for every provider, claude-code included: save requires
// --provider, so a bare hint would fail when followed. Without --provider the
// hint is the generic '<name>' form (dnat).
func TestPrintListTable_ProviderHint(t *testing.T) {
	rows := []listRow{{Provider: "claude-code", LocalID: "aaaaaaaa-1111-1111-1111-111111111111", Title: "x", LastActivity: time.Now()}}

	cases := []struct {
		name     string
		provider string
		wantLine string
	}{
		{"claude-code named", provider.NameClaudeCode, "Use 'confab save --provider claude-code <local-id>' to upload."},
		{"codex named", provider.NameCodex, "Use 'confab save --provider codex <local-id>' to upload."},
		{"cursor named", provider.NameCursor, "Use 'confab save --provider cursor <local-id>' to upload."},
		{"opencode named", provider.NameOpencode, "Use 'confab save --provider opencode <local-id>' to upload."},
		{"no provider", "", "Use 'confab save --provider <name> <local-id>' to upload."},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(t, func() { printListTable(rows, listOptions{providerName: tc.provider}) })
			if !strings.Contains(out, tc.wantLine) {
				t.Errorf("output missing %q\ngot:\n%s", tc.wantLine, out)
			}
		})
	}
}
