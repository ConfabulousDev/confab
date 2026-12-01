package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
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
	stub    *template.Template
	payload *template.Template
}

var bundledSkills = map[string]bundledSkill{
	retroSkillName: {stub: retroStub, payload: retroPayload},
}

// bundledSkillNames lists the shipped skills in install order.
var bundledSkillNames = []string{retroSkillName}

// skillTarget is what a bundled skill's stub and payload are rendered for.
type skillTarget struct {
	Provider string
}

// IsCodex reports whether the target is Codex, whose local transcripts are
// rollouts rather than Claude-style project JSONL.
func (t skillTarget) IsCodex() bool { return t.Provider == SkillProviderCodex }

// BundledSkillNames returns the shipped skill names in install order.
func BundledSkillNames() []string {
	return append([]string(nil), bundledSkillNames...)
}

// SkillPath returns the provider-local SKILL.md path for name.
func SkillPath(stateDir, name string) string {
	return filepath.Join(stateDir, "skills", name, "SKILL.md")
}

func lookupBundledSkill(name string) (bundledSkill, error) {
	skill, ok := bundledSkills[name]
	if !ok {
		return bundledSkill{}, fmt.Errorf("unknown bundled skill %q (available: %s)", name, strings.Join(bundledSkillNames, ", "))
	}
	return skill, nil
}

// renderSkillTemplate renders one of skill name's templates for providerName.
func renderSkillTemplate(tmpl *template.Template, providerName, name string) (string, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, skillTarget{Provider: providerName}); err != nil {
		return "", fmt.Errorf("render %s skill: %w", name, err)
	}
	return buf.String(), nil
}

// bundledSkillStub returns the SKILL.md installed for name: a short stub that
// tells the agent to run `confab skills show <name> --provider <providerName>`.
func bundledSkillStub(providerName, name string) (string, error) {
	skill, err := lookupBundledSkill(name)
	if err != nil {
		return "", err
	}
	return renderSkillTemplate(skill.stub, providerName, name)
}

// BundledSkillPayload returns the full instructions for name, rendered for
// providerName. `confab skills show` prints it; the installed stub tells the
// agent to run that command.
func BundledSkillPayload(providerName, name string) (string, error) {
	skill, err := lookupBundledSkill(name)
	if err != nil {
		return "", err
	}
	return renderSkillTemplate(skill.payload, providerName, name)
}

// InstallBundledSkills installs every shipped skill into stateDir. It is
// idempotent: a skill already holding the current stub is left untouched.
func InstallBundledSkills(stateDir, providerName string) error {
	for _, name := range bundledSkillNames {
		if err := InstallBundledSkill(stateDir, providerName, name); err != nil {
			return err
		}
	}
	return nil
}

// InstallBundledSkill writes one shipped skill's stub to stateDir. A file
// that already holds the stub is left untouched (no write, no backup). A file
// that differs is backed up to SKILL.md.bak, replacing any earlier backup,
// before it is overwritten; if the backup write fails, the install aborts
// rather than overwriting user content.
func InstallBundledSkill(stateDir, providerName, name string) error {
	content, err := bundledSkillStub(providerName, name)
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
	for _, name := range bundledSkillNames {
		if err := UninstallBundledSkill(stateDir, name); err != nil {
			return err
		}
	}
	return nil
}

func UninstallBundledSkill(stateDir, name string) error {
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
