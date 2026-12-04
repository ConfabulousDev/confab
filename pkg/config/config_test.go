package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestEnsureAuthenticatedFor guards the auth gate every backend command goes
// through. A regression that green-lights an unconfigured install would surface
// as confusing API errors instead of telling the user how to log in. The
// message depends on the binding: the default binding says "confab login"; a
// custom config dir says to run setup for that dir (kata r50m).
func TestEnsureAuthenticatedFor(t *testing.T) {
	const loginMsg = "not authenticated. Run 'confab login' first"
	const setupMsg = "not authenticated. Run 'confab setup' for this config dir first"
	custom := Binding{Provider: "claude-code", Dir: "/custom/dir"}
	tests := []struct {
		name       string
		binding    Binding
		config     *UploadConfig // nil = no config file
		rawConfig  string        // written verbatim instead of config when set
		wantErrSub string        // "" = expect success
		wantNoBind bool          // error must wrap ErrNoBinding
	}{
		{name: "default: missing config file", binding: Binding{IsDefault: true}, wantErrSub: loginMsg},
		{name: "default: empty config", binding: Binding{IsDefault: true}, config: &UploadConfig{}, wantErrSub: loginMsg},
		{name: "default: missing api key", binding: Binding{IsDefault: true}, config: &UploadConfig{BackendURL: "https://api.example.com"}, wantErrSub: loginMsg},
		{name: "default: missing backend url", binding: Binding{IsDefault: true}, config: &UploadConfig{APIKey: "cfb_test-key"}, wantErrSub: loginMsg},
		{name: "default: both present", binding: Binding{IsDefault: true}, config: &UploadConfig{BackendURL: "https://api.example.com", APIKey: "cfb_test-key"}},
		{name: "default: unreadable config", binding: Binding{IsDefault: true}, rawConfig: "{not json", wantErrSub: "failed to get config"},
		{name: "custom: unreadable config", binding: custom, rawConfig: "{not json", wantErrSub: "failed to get config"},
		{name: "custom: no binding stored", binding: custom, config: &UploadConfig{BackendURL: "https://api.example.com", APIKey: "cfb_test-key"}, wantErrSub: "no confab binding", wantNoBind: true},
		{
			name:       "custom: binding with empty creds",
			binding:    custom,
			config:     &UploadConfig{Bindings: map[string]map[string]BindingCreds{"claude-code": {"/custom/dir": {}}}},
			wantErrSub: setupMsg,
		},
		{
			name:    "custom: binding with creds",
			binding: custom,
			config: &UploadConfig{Bindings: map[string]map[string]BindingCreds{
				"claude-code": {"/custom/dir": {BackendURL: "https://custom.example", APIKey: "cfb_custom-key"}},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("CONFAB_CONFIG_PATH", configPath)
			var data []byte
			switch {
			case tt.rawConfig != "":
				data = []byte(tt.rawConfig)
			case tt.config != nil:
				var err error
				if data, err = json.Marshal(tt.config); err != nil {
					t.Fatalf("marshal config: %v", err)
				}
			}
			if data != nil {
				if err := os.WriteFile(configPath, data, 0600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			cfg, err := EnsureAuthenticatedFor(tt.binding)
			if tt.wantErrSub != "" {
				if err == nil {
					t.Fatalf("EnsureAuthenticatedFor() error = nil, want error containing %q", tt.wantErrSub)
				}
				if !strings.Contains(err.Error(), tt.wantErrSub) {
					t.Errorf("EnsureAuthenticatedFor() error = %q, want substring %q", err.Error(), tt.wantErrSub)
				}
				if tt.wantNoBind != errors.Is(err, ErrNoBinding) {
					t.Errorf("errors.Is(err, ErrNoBinding) = %v, want %v (err %v)", !tt.wantNoBind, tt.wantNoBind, err)
				}
				if cfg != nil {
					t.Errorf("EnsureAuthenticatedFor() cfg = %+v, want nil on error", cfg)
				}
				return
			}
			if err != nil {
				t.Fatalf("EnsureAuthenticatedFor() error = %v, want nil", err)
			}
			if cfg == nil || cfg.BackendURL == "" || cfg.APIKey == "" {
				t.Fatalf("EnsureAuthenticatedFor() cfg = %+v, want credentials", cfg)
			}
		})
	}
}

// TestSaveUploadConfigDirPermissions pins the documented invariant
// (pkg/config/README.md: 0700 for ~/.confab) that SaveUploadConfig creates
// the config directory with owner-only permissions, since it holds
// config.json with the API key. Skipped on Windows where Unix mode bits
// don't apply.
func TestSaveUploadConfigDirPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits not applicable on Windows")
	}
	tmpDir := t.TempDir()
	// Point at a not-yet-existing subdirectory so SaveUploadConfig must
	// create it (MkdirAll only sets the mode on dirs it creates).
	confabDir := filepath.Join(tmpDir, "dotconfab")
	configPath := filepath.Join(confabDir, "config.json")
	t.Setenv("CONFAB_CONFIG_PATH", configPath)

	cfg := &UploadConfig{BackendURL: "https://api.example.com", APIKey: "cfb_test-key-1234567890"}
	if err := SaveUploadConfig(cfg); err != nil {
		t.Fatalf("SaveUploadConfig failed: %v", err)
	}

	info, err := os.Stat(confabDir)
	if err != nil {
		t.Fatalf("stat config dir: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("config dir perms = %o, want %o", got, 0o700)
	}
}

func TestValidateBackendURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{
			name:    "valid https URL",
			url:     "https://example.com",
			wantErr: false,
		},
		{
			name:    "valid http URL",
			url:     "http://localhost:8080",
			wantErr: false,
		},
		{
			name:    "empty URL is allowed",
			url:     "",
			wantErr: false,
		},
		{
			name:    "missing scheme",
			url:     "example.com",
			wantErr: true,
		},
		{
			name:    "invalid scheme",
			url:     "ftp://example.com",
			wantErr: true,
		},
		{
			name:    "missing host",
			url:     "https://",
			wantErr: true,
		},
		{
			name:    "just scheme",
			url:     "https",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateBackendURL(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateBackendURL(%q) error = %v, wantErr %v", tt.url, err, tt.wantErr)
			}
		})
	}
}

func TestValidateAPIKey(t *testing.T) {
	tests := []struct {
		name    string
		apiKey  string
		wantErr bool
	}{
		{
			name:    "valid production key",
			apiKey:  "cfb_abcdefghijklmnopqrstuvwxyz12345678901234",
			wantErr: false,
		},
		{
			name:    "valid shorter key",
			apiKey:  "cfb_test1234567890123456",
			wantErr: false,
		},
		{
			name:    "missing cfb_ prefix",
			apiKey:  "sk_live_abcdefghijklmnopqrstuvwxyz123456",
			wantErr: true,
		},
		{
			name:    "empty is allowed",
			apiKey:  "",
			wantErr: false,
		},
		{
			name:    "too short",
			apiKey:  "short",
			wantErr: true,
		},
		{
			name:    "contains space",
			apiKey:  "key with space123456",
			wantErr: true,
		},
		{
			name:    "contains newline",
			apiKey:  "key\nwith\nnewlines1234",
			wantErr: true,
		},
		{
			name:    "contains tab",
			apiKey:  "key\twith\ttab12345",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateAPIKey(tt.apiKey)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateAPIKey(%q) error = %v, wantErr %v", tt.apiKey, err, tt.wantErr)
			}
		})
	}
}

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantLevel string
		wantErr   bool
	}{
		{"debug lowercase", "debug", "DEBUG", false},
		{"debug uppercase", "DEBUG", "DEBUG", false},
		{"debug mixed case", "Debug", "DEBUG", false},
		{"info lowercase", "info", "INFO", false},
		{"info uppercase", "INFO", "INFO", false},
		{"empty defaults to info", "", "INFO", false},
		{"warn lowercase", "warn", "WARN", false},
		{"warning alias", "warning", "WARN", false},
		{"error lowercase", "error", "ERROR", false},
		{"error uppercase", "ERROR", "ERROR", false},
		{"with whitespace", "  debug  ", "DEBUG", false},
		{"invalid level", "trace", "INFO", true},
		{"invalid level verbose", "verbose", "INFO", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, err := ParseLogLevel(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("ParseLogLevel(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
				return
			}
			if level.String() != tt.wantLevel {
				t.Errorf("ParseLogLevel(%q) = %v, want %v", tt.input, level.String(), tt.wantLevel)
			}
		})
	}
}

func TestGetDefaultRedactionPatterns(t *testing.T) {
	patterns := GetDefaultRedactionPatterns()

	// Should have multiple default patterns
	if len(patterns) < 5 {
		t.Errorf("Expected at least 5 default patterns, got %d", len(patterns))
	}

	// Verify pattern structure
	for i, pattern := range patterns {
		if pattern.Name == "" {
			t.Errorf("Pattern %d has empty name", i)
		}
		// Must have at least one of Pattern or FieldPattern
		if pattern.Pattern == "" && pattern.FieldPattern == "" {
			t.Errorf("Pattern %d (%s) has neither pattern nor field_pattern", i, pattern.Name)
		}
		if pattern.Type == "" {
			t.Errorf("Pattern %d (%s) has empty type", i, pattern.Name)
		}
	}
}

func TestEnsureDefaultRedaction(t *testing.T) {
	// Create temp directory for config
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.json")

	// Set up test environment
	oldEnv := os.Getenv("CONFAB_CONFIG_PATH")
	os.Setenv("CONFAB_CONFIG_PATH", configPath)
	defer os.Setenv("CONFAB_CONFIG_PATH", oldEnv)

	t.Run("creates default redaction when config doesn't exist", func(t *testing.T) {
		// Remove config file if it exists
		os.Remove(configPath)

		added, err := EnsureDefaultRedaction()
		if err != nil {
			t.Fatalf("EnsureDefaultRedaction failed: %v", err)
		}
		if !added {
			t.Error("Expected added=true for new config")
		}

		// Verify config was created with redaction enabled
		cfg, err := GetUploadConfig()
		if err != nil {
			t.Fatalf("GetUploadConfig failed: %v", err)
		}
		if cfg.Redaction == nil {
			t.Fatal("Expected redaction config to be set")
		}
		if !cfg.Redaction.Enabled {
			t.Error("Expected redaction to be enabled by default")
		}
		// Patterns array should be empty - default patterns are applied at runtime
		if len(cfg.Redaction.Patterns) != 0 {
			t.Errorf("Expected empty patterns array, got %d", len(cfg.Redaction.Patterns))
		}
		// use_default_patterns should be explicitly set to true
		if cfg.Redaction.UseDefaultPatterns == nil {
			t.Error("Expected UseDefaultPatterns to be explicitly set, got nil")
		} else if !*cfg.Redaction.UseDefaultPatterns {
			t.Error("Expected UseDefaultPatterns to be true")
		}
	})

	t.Run("does not overwrite existing redaction config", func(t *testing.T) {
		// Create config with redaction disabled
		cfg := &UploadConfig{
			BackendURL: "https://example.com",
			APIKey:     "cfb_test-key-1234567890",
			Redaction: &RedactionConfig{
				Enabled:  false,
				Patterns: []RedactionPattern{{Name: "Custom", Pattern: "custom", Type: "custom"}},
			},
		}
		if err := SaveUploadConfig(cfg); err != nil {
			t.Fatalf("SaveUploadConfig failed: %v", err)
		}

		added, err := EnsureDefaultRedaction()
		if err != nil {
			t.Fatalf("EnsureDefaultRedaction failed: %v", err)
		}
		if added {
			t.Error("Expected added=false when redaction already exists")
		}

		// Verify config was not changed
		cfg2, err := GetUploadConfig()
		if err != nil {
			t.Fatalf("GetUploadConfig failed: %v", err)
		}
		if cfg2.Redaction.Enabled {
			t.Error("Redaction should still be disabled")
		}
		if len(cfg2.Redaction.Patterns) != 1 {
			t.Errorf("Expected 1 custom pattern, got %d", len(cfg2.Redaction.Patterns))
		}
		if cfg2.Redaction.Patterns[0].Name != "Custom" {
			t.Error("Custom pattern was overwritten")
		}
	})

	t.Run("adds redaction to existing config without redaction", func(t *testing.T) {
		// Create config without redaction
		cfg := &UploadConfig{
			BackendURL: "https://example.com",
			APIKey:     "cfb_test-key-1234567890",
		}
		if err := SaveUploadConfig(cfg); err != nil {
			t.Fatalf("SaveUploadConfig failed: %v", err)
		}

		added, err := EnsureDefaultRedaction()
		if err != nil {
			t.Fatalf("EnsureDefaultRedaction failed: %v", err)
		}
		if !added {
			t.Error("Expected added=true when redaction is missing")
		}

		// Verify redaction was added
		cfg2, err := GetUploadConfig()
		if err != nil {
			t.Fatalf("GetUploadConfig failed: %v", err)
		}
		if cfg2.Redaction == nil {
			t.Fatal("Expected redaction config to be set")
		}
		if !cfg2.Redaction.Enabled {
			t.Error("Expected redaction to be enabled")
		}
		// Verify other fields preserved
		if cfg2.BackendURL != "https://example.com" {
			t.Error("BackendURL was not preserved")
		}
		if cfg2.APIKey != "cfb_test-key-1234567890" {
			t.Error("APIKey was not preserved")
		}
	})
}

// TestReadFileIfExists: a missing file is not an error but reports
// exists=false; a present file (even an empty one) reports its bytes; any
// other read failure is an error, never mistaken for "missing" (callers
// would otherwise overwrite a file they could not read).
func TestReadFileIfExists(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing file", func(t *testing.T) {
		data, exists, err := ReadFileIfExists(filepath.Join(dir, "missing.json"))
		if err != nil || exists || data != nil {
			t.Errorf("missing file = (%q, %v, %v), want (nil, false, nil)", data, exists, err)
		}
	})

	t.Run("present file", func(t *testing.T) {
		path := filepath.Join(dir, "present.json")
		if err := os.WriteFile(path, []byte(`{"a":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		data, exists, err := ReadFileIfExists(path)
		if err != nil || !exists || string(data) != `{"a":1}` {
			t.Errorf("present file = (%q, %v, %v), want (`{\"a\":1}`, true, nil)", data, exists, err)
		}
	})

	t.Run("empty file exists", func(t *testing.T) {
		path := filepath.Join(dir, "empty.json")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		data, exists, err := ReadFileIfExists(path)
		if err != nil || !exists || len(data) != 0 {
			t.Errorf("empty file = (%q, %v, %v), want (\"\", true, nil)", data, exists, err)
		}
	})

	t.Run("directory is an error", func(t *testing.T) {
		data, exists, err := ReadFileIfExists(dir)
		if err == nil || exists || data != nil {
			t.Errorf("directory = (%q, %v, %v), want (nil, false, error)", data, exists, err)
		}
	})

	t.Run("parent is a file is an error", func(t *testing.T) {
		parent := filepath.Join(dir, "plain")
		if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, exists, err := ReadFileIfExists(filepath.Join(parent, "child.json")); err == nil || exists {
			t.Errorf("path under a regular file = (exists %v, err %v), want (false, error)", exists, err)
		}
	})

	t.Run("permission denied is an error", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("file permissions are not enforced here")
		}
		path := filepath.Join(dir, "locked.json")
		if err := os.WriteFile(path, []byte("{}"), 0o000); err != nil {
			t.Fatal(err)
		}
		if _, exists, err := ReadFileIfExists(path); err == nil || exists {
			t.Errorf("unreadable file = (exists %v, err %v), want (false, error)", exists, err)
		}
	})
}
