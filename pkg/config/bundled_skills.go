package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/ConfabulousDev/confab/pkg/pathcanon"
)

const (
	SkillProviderClaude   = "claude-code"
	SkillProviderCodex    = "codex"
	SkillProviderOpencode = "opencode"
	SkillProviderCursor   = "cursor"
)

// bundledSkill pairs a skill's installed SKILL.md stub with the full
// instructions (payload) that `confab skills show <name>` prints.
type bundledSkill struct {
	name    string
	stub    *template.Template
	payload *template.Template
}

// bundledSkills is the one registry of shipped skills, in install order.
var bundledSkills = []bundledSkill{
	{name: retroSkillName, stub: retroStub, payload: retroPayload},
}

// skillTarget is what a bundled skill's stub and payload are rendered for.
// ConfigDir is the canonical config dir whose backend binding the skill's
// confab commands target; it is set only for claude-code, the one provider
// with per-config-dir bindings (kata jpdh). StateDir is the canonical local
// state dir the payload's raw-transcript glob is rooted at; it is set only
// when rendering a payload (the stub has no glob).
type skillTarget struct {
	Provider  string
	ConfigDir string
	StateDir  string
}

// Flags renders the --provider (and, when set, --config-dir) flags that route
// a skill's confab commands to the target's backend binding. The dir is
// single-quoted for the shell, since it may contain spaces.
func (t skillTarget) Flags() string {
	flags := "--provider " + t.Provider
	if t.ConfigDir != "" {
		flags += " --config-dir " + ShellSingleQuote(t.ConfigDir)
	}
	return flags
}

// ShellSingleQuote wraps s in POSIX single quotes so a shell passes it through
// verbatim as one word. Each embedded single quote closes the quoted run,
// adds a backslash-escaped quote, and reopens it.
func ShellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// IsCodex reports whether the target is Codex, whose local transcripts are
// rollouts rather than Claude-style project JSONL.
func (t skillTarget) IsCodex() bool { return t.Provider == SkillProviderCodex }

// RawGlob is the Glob pattern for a session's local raw transcript under
// StateDir, with <external_id> left for the agent to fill in. It is empty for
// providers without a local lookup (Cursor and OpenCode go straight to
// `confab session download`; kata 8n1q tracks adding theirs).
func (t skillTarget) RawGlob() string {
	switch t.Provider {
	case SkillProviderClaude:
		return filepath.Join(t.StateDir, "projects", "**", "<external_id>.jsonl")
	case SkillProviderCodex:
		return filepath.Join(t.StateDir, "sessions", "**", "rollout-*<external_id>.jsonl")
	default:
		return ""
	}
}

// BundledSkillNames returns the shipped skill names in install order.
func BundledSkillNames() []string {
	names := make([]string, len(bundledSkills))
	for i, skill := range bundledSkills {
		names[i] = skill.name
	}
	return names
}

// SkillPath returns the provider-local SKILL.md path for name.
func SkillPath(stateDir, name string) string {
	return filepath.Join(stateDir, "skills", name, "SKILL.md")
}

func lookupBundledSkill(name string) (bundledSkill, error) {
	for _, skill := range bundledSkills {
		if skill.name == name {
			return skill, nil
		}
	}
	return bundledSkill{}, fmt.Errorf("unknown bundled skill %q (available: %s)", name, strings.Join(BundledSkillNames(), ", "))
}

// renderSkillTemplate renders one of skill name's templates for providerName,
// configDir and stateDir ("" for none). Both dirs are canonicalized (configDir
// to the form bindings are keyed by), so every spelling of a dir renders the
// same text.
func renderSkillTemplate(tmpl *template.Template, providerName, configDir, stateDir, name string) (string, error) {
	target := skillTarget{
		Provider:  providerName,
		ConfigDir: pathcanon.CanonicalDir(configDir),
		StateDir:  pathcanon.CanonicalDir(stateDir),
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, target); err != nil {
		return "", fmt.Errorf("render %s skill: %w", name, err)
	}
	return buf.String(), nil
}

// bundledSkillStub returns the SKILL.md installed for name: a short stub that
// tells the agent to run `confab skills show <name>` with the target's flags.
func bundledSkillStub(providerName, configDir, name string) (string, error) {
	skill, err := lookupBundledSkill(name)
	if err != nil {
		return "", err
	}
	return renderSkillTemplate(skill.stub, providerName, configDir, "", name)
}

// BundledSkillPayload returns the full instructions for name, rendered for
// providerName and configDir ("" for the provider's default binding).
// stateDir is the provider's local state dir (for claude-code, configDir when
// set), where the payload looks for local raw transcripts; it is required.
// `confab skills show` prints it; the installed stub tells the agent to run
// that command with the same flags.
func BundledSkillPayload(providerName, configDir, stateDir, name string) (string, error) {
	skill, err := lookupBundledSkill(name)
	if err != nil {
		return "", err
	}
	if stateDir == "" {
		return "", fmt.Errorf("render %s skill: no state dir for provider %s", name, providerName)
	}
	return renderSkillTemplate(skill.payload, providerName, configDir, stateDir, name)
}

// InstallBundledSkills installs every shipped skill into stateDir. It is
// idempotent: a skill already holding the current stub is left untouched.
func InstallBundledSkills(stateDir, providerName string) error {
	for _, skill := range bundledSkills {
		if err := installBundledSkill(stateDir, providerName, skill.name); err != nil {
			return err
		}
	}
	return nil
}

// installBundledSkill writes one shipped skill's stub to stateDir. A
// claude-code stub bakes stateDir in as --config-dir, so the skill targets the
// backend bound to the dir it was installed into (kata jpdh). A file that
// already holds the stub is left untouched (no write, no backup). A file that
// differs is backed up to SKILL.md.bak, replacing any earlier backup, before
// it is overwritten; if the backup write fails, the install aborts rather than
// overwriting user content.
func installBundledSkill(stateDir, providerName, name string) error {
	configDir := ""
	if providerName == SkillProviderClaude {
		configDir = stateDir
	}
	content, err := bundledSkillStub(providerName, configDir, name)
	if err != nil {
		return err
	}
	path := SkillPath(stateDir, name)

	existing, readErr := os.ReadFile(path)
	if readErr == nil {
		if string(existing) == content {
			return nil
		}
		if writeErr := os.WriteFile(path+".bak", existing, 0o644); writeErr != nil {
			return writeErr
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// UninstallBundledSkills removes every shipped skill directory from stateDir.
func UninstallBundledSkills(stateDir string) error {
	for _, skill := range bundledSkills {
		if err := uninstallBundledSkill(stateDir, skill.name); err != nil {
			return err
		}
	}
	return nil
}

// uninstallBundledSkill removes one shipped skill's directory from stateDir;
// a skill that is not installed is not an error.
func uninstallBundledSkill(stateDir, name string) error {
	dir := filepath.Dir(SkillPath(stateDir, name))
	if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func IsBundledSkillInstalled(stateDir, name string) bool {
	_, err := os.Stat(SkillPath(stateDir, name))
	return err == nil
}
