package provider

import (
	"slices"
	"strings"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
)

// TestRegistryIsOneOrderedList pins that the registry is the single source of
// provider names (kata 87cd): All() and OrderedNames() agree in order, every
// name round-trips through Get, and no name is registered twice.
func TestRegistryIsOneOrderedList(t *testing.T) {
	all := All()
	names := OrderedNames()
	if len(all) == 0 {
		t.Fatal("All() is empty: the registry must list every provider")
	}
	if len(all) != len(names) {
		t.Fatalf("All() has %d providers but OrderedNames() has %d names", len(all), len(names))
	}
	seen := make(map[string]bool, len(all))
	for i, p := range all {
		if p.Name() != names[i] {
			t.Errorf("All()[%d].Name() = %q but OrderedNames()[%d] = %q: both must follow registry order", i, p.Name(), i, names[i])
		}
		if seen[p.Name()] {
			t.Errorf("provider %q is registered twice", p.Name())
		}
		seen[p.Name()] = true
		got, err := Get(p.Name())
		if err != nil {
			t.Errorf("Get(%q) for a registered provider: %v", p.Name(), err)
			continue
		}
		if got.Name() != p.Name() {
			t.Errorf("Get(%q).Name() = %q", p.Name(), got.Name())
		}
	}
}

// TestRegistryOrder pins the canonical order every per-provider listing
// (detection, status, setup, remove, uninstall, help) follows.
func TestRegistryOrder(t *testing.T) {
	want := []string{NameClaudeCode, NameCodex, NameOpencode, NameCursor}
	if got := OrderedNames(); !slices.Equal(got, want) {
		t.Fatalf("OrderedNames() = %v, want %v", got, want)
	}
}

// TestRegistryAccessorsReturnCopies guards against a caller mutating the
// registry through a returned slice.
func TestRegistryAccessorsReturnCopies(t *testing.T) {
	all := All()
	if len(all) == 0 {
		t.Fatal("All() is empty: the registry must list every provider")
	}
	all[0] = nil
	if All()[0] == nil {
		t.Error("All() must return a fresh copy; mutating it changed the registry")
	}
	names := OrderedNames()
	names[0] = "mutated"
	if OrderedNames()[0] == "mutated" {
		t.Error("OrderedNames() must return a fresh copy; mutating it changed the registry")
	}
}

func TestNamesHelpListsEveryProviderInRegistryOrder(t *testing.T) {
	want := "claude-code, codex, opencode, or cursor"
	if got := NamesHelp(); got != want {
		t.Fatalf("NamesHelp() = %q, want %q", got, want)
	}
}

func TestGetUnknownProviderErrorListsEveryProvider(t *testing.T) {
	_, err := Get("openai")
	if err == nil {
		t.Fatal("Get(\"openai\"): want an error, got nil")
	}
	want := `unsupported provider "openai" (expected one of: ` + NamesHelp() + ")"
	if err.Error() != want {
		t.Errorf("Get(\"openai\") error = %q, want %q", err.Error(), want)
	}
	for _, name := range OrderedNames() {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("unknown-provider error does not name %q: %q", name, err.Error())
		}
	}
}

// TestSkillProviderConstantsMatchProviderNames guards the import-cycle copy of
// the provider names in pkg/config (kata 87cd D4): pkg/config cannot import
// this package, so its SkillProvider* constants must be kept equal by hand.
func TestSkillProviderConstantsMatchProviderNames(t *testing.T) {
	pairs := map[string]string{
		NameClaudeCode: config.SkillProviderClaude,
		NameCodex:      config.SkillProviderCodex,
		NameOpencode:   config.SkillProviderOpencode,
		NameCursor:     config.SkillProviderCursor,
	}
	for _, name := range OrderedNames() {
		skillName, ok := pairs[name]
		if !ok {
			t.Errorf("provider %q has no config.SkillProvider* constant: add one and pair it here", name)
			continue
		}
		if skillName != name {
			t.Errorf("config.SkillProvider* for %q = %q; it must equal the provider name", name, skillName)
		}
	}
}
