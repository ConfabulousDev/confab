package provider

import "github.com/ConfabulousDev/confab/pkg/config"

// InstallSkills installs the bundled skill stubs (/retro) under p's state
// dir. A GetWithDir override is honored because StateDir returns it.
func InstallSkills(p Provider) error {
	dir, err := p.StateDir()
	if err != nil {
		return err
	}
	return config.InstallBundledSkills(dir, p.Name())
}

// UninstallSkills removes the bundled skills from p's state dir.
func UninstallSkills(p Provider) error {
	dir, err := p.StateDir()
	if err != nil {
		return err
	}
	return config.UninstallBundledSkills(dir)
}

// IsSkillInstalled reports whether the bundled skill name exists under p's
// state dir. It returns false when the state dir can't be resolved.
func IsSkillInstalled(p Provider, name string) bool {
	dir, err := p.StateDir()
	if err != nil {
		return false
	}
	return config.IsBundledSkillInstalled(dir, name)
}
