// ABOUTME: Tests for clientForFlags — the shared --provider/--config-dir resolver
// ABOUTME: used by the retrieval commands to target per-(provider, config-dir) backends.
package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/pathcanon"
	"github.com/ConfabulousDev/confab/pkg/provider"
)

// TestClientForFlags_NoFlagsUsesDefault confirms the no-flag path resolves the
// default (top-level) binding unchanged.
func TestClientForFlags_NoFlagsUsesDefault(t *testing.T) {
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
	})

	client, err := clientForFlags("", "")
	if err != nil {
		t.Fatalf("clientForFlags() error = %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

// TestClientForFlags_ExplicitBinding resolves the backend stored under the
// non-default binding for the given (provider, config-dir).
func TestClientForFlags_ExplicitBinding(t *testing.T) {
	customDir := pathcanon.CanonicalDir(t.TempDir())
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
		Bindings: map[string]map[string]config.BindingCreds{
			provider.NameClaudeCode: {
				customDir: {BackendURL: "https://custom.example", APIKey: "cfb_custom_22222222222"},
			},
		},
	})

	client, err := clientForFlags(provider.NameClaudeCode, customDir)
	if err != nil {
		t.Fatalf("clientForFlags() error = %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

// TestClientForFlags_ConfigDirRequiresProvider mirrors setup.go validation:
// --config-dir without --provider is an error.
func TestClientForFlags_ConfigDirRequiresProvider(t *testing.T) {
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
	})

	_, err := clientForFlags("", "/some/dir")
	if err == nil {
		t.Fatal("expected error: --config-dir requires --provider")
	}
}

// TestClientForFlags_NoBindingSurfaced surfaces ErrNoBinding when the requested
// binding has no stored credentials.
func TestClientForFlags_NoBindingSurfaced(t *testing.T) {
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
	})

	_, err := clientForFlags(provider.NameClaudeCode, "/no/such/dir")
	if err == nil {
		t.Fatal("expected error for missing binding")
	}
	if !errors.Is(err, config.ErrNoBinding) {
		t.Errorf("expected ErrNoBinding, got %v", err)
	}
}

// TestClientForFlags_UnknownProvider rejects an unrecognized provider name.
func TestClientForFlags_UnknownProvider(t *testing.T) {
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
	})

	_, err := clientForFlags("not-a-provider", "/some/dir")
	if err == nil {
		t.Fatal("expected error for unknown provider")
	}
}

// TestClientForFlags_UnsupportedConfigDirFailsFast: a --config-dir for a
// provider that cannot use one fails with "not yet supported" instead of an
// ErrNoBinding hint pointing at a setup command that would itself fail (kata
// r50m).
func TestClientForFlags_UnsupportedConfigDirFailsFast(t *testing.T) {
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
	})

	_, err := clientForFlags(provider.NameCodex, t.TempDir())
	if err == nil {
		t.Fatal("expected error: --config-dir not supported for codex")
	}
	if !strings.Contains(err.Error(), `custom --config-dir is not yet supported for provider "codex"`) {
		t.Errorf("error = %q, want the not-yet-supported message", err)
	}
	if errors.Is(err, config.ErrNoBinding) || strings.Contains(err.Error(), "confab setup") {
		t.Errorf("error = %q, must not hint at a setup command that cannot succeed", err)
	}
}

// TestClientForFlags_NoBindingHintNamesSetupCommand: an unbound claude-code
// dir names the exact setup command that creates the binding.
func TestClientForFlags_NoBindingHintNamesSetupCommand(t *testing.T) {
	seedConfig(t, config.UploadConfig{
		BackendURL: "https://default.example",
		APIKey:     "cfb_default_11111111111",
	})

	_, err := clientForFlags(provider.NameClaudeCode, "/no/such/dir")
	want := "run 'confab setup --provider claude-code --config-dir /no/such/dir' first"
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("error = %v, want suffix %q", err, want)
	}
}

// TestClientForFlags_NotLoggedInSaysLogin: with no flags and no credentials the
// error tells the user to log in, not to set up a config dir they never named.
func TestClientForFlags_NotLoggedInSaysLogin(t *testing.T) {
	seedConfig(t, config.UploadConfig{})

	_, err := clientForFlags("", "")
	if err == nil || !strings.Contains(err.Error(), "Run 'confab login' first") {
		t.Fatalf("error = %v, want \"Run 'confab login' first\"", err)
	}
}
