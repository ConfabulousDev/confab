// ABOUTME: CLI commands for managing bundled provider skills installed by confab.
// ABOUTME: confab skills add/remove/show — add/remove manage the installed stubs; show prints a skill's instructions.
package cmd

import (
	"errors"
	"fmt"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/spf13/cobra"
)

var (
	skillsProviderName  string
	skillsShowConfigDir string
)

var skillsCmd = &cobra.Command{
	Use:   "skills",
	Short: "Manage Confabulous Code skills",
	Long: `Add, remove, or show bundled Confabulous Code skills for supported providers.

The installed SKILL.md is a short stub that tells the agent to run
"confab skills show <name> --provider <provider>" (plus --config-dir <dir> for
a Claude Code install), so a skill's instructions always match the installed
confab version.`,
}

var skillsAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Install skills",
	Long: `Installs bundled Confabulous Code skills for detected providers by default.

Installs:
- /retro skill for reviewing and discussing session transcripts`,
	RunE: func(cmd *cobra.Command, args []string) error {
		logger.Info("Running skills add command")

		targets, err := skillsAddTargets()
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			fmt.Println("No supported provider CLIs detected; no skills installed.")
			return nil
		}
		for _, p := range targets {
			fmt.Printf("Installing %s skills...\n", p.Name())
			if err := p.InstallSkills(); err != nil {
				logger.Error("Failed to install %s skills: %v", p.Name(), err)
				return fmt.Errorf("failed to install %s skills: %w", p.Name(), err)
			}
			stateDir, err := p.StateDir()
			if err != nil {
				return fmt.Errorf("failed to get %s state directory: %w", p.Name(), err)
			}
			logger.Info("%s skills installed in %s/skills/", p.Name(), stateDir)
			fmt.Printf("✓ %s skills installed in %s/skills/\n", p.Name(), stateDir)
		}
		fmt.Println()
		fmt.Println("Available skills:")
		fmt.Println("  /retro — review and discuss session transcripts")

		return nil
	},
}

var skillsRemoveCmd = &cobra.Command{
	Use:   "remove",
	Short: "Remove skills",
	Long:  `Removes bundled Confabulous Code skills from all supported providers by default.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		logger.Info("Running skills remove command")

		targets, err := skillsRemoveTargets()
		if err != nil {
			return err
		}
		for _, p := range targets {
			fmt.Printf("Removing %s skills...\n", p.Name())
			if err := p.UninstallSkills(); err != nil {
				logger.Error("Failed to remove %s skills: %v", p.Name(), err)
				return fmt.Errorf("failed to remove %s skills: %w", p.Name(), err)
			}
		}

		fmt.Println("✓ Skills removed.")

		return nil
	},
}

var skillsShowCmd = &cobra.Command{
	Use:   "show <name>",
	Short: "Print a skill's instructions",
	Long: `Prints the full instructions for a bundled skill, rendered for --provider
(required). The installed skill stub tells the agent to run this command.

--config-dir (claude-code only) is passed through into the instructions'
confab commands, so they target the backend bound to that config dir.`,
	Example: `  confab skills show retro --provider claude-code
  confab skills show retro --provider claude-code --config-dir ~/work-claude`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if skillsProviderName == "" {
			return errors.New(`required flag(s) "provider" not set`)
		}
		providerName, err := provider.NormalizeName(skillsProviderName)
		if err != nil {
			return err
		}
		// A custom config dir is claude-code only; GetWithDir enforces that
		// rule for every --config-dir command.
		p, err := provider.GetWithDir(providerName, skillsShowConfigDir)
		if err != nil {
			return err
		}
		// The payload's local raw-transcript glob is rooted at the provider's
		// state dir: the --config-dir override, or the env-aware default.
		stateDir, err := p.StateDir()
		if err != nil {
			return err
		}
		payload, err := config.BundledSkillPayload(providerName, skillsShowConfigDir, stateDir, args[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(cmd.OutOrStdout(), payload)
		return err
	},
}

func skillsAddTargets() ([]provider.Provider, error) {
	return detectedOrNamedProviders(skillsProviderName)
}

func skillsRemoveTargets() ([]provider.Provider, error) {
	return allOrNamedProviders(skillsProviderName)
}

func init() {
	skillsCmd.PersistentFlags().StringVar(&skillsProviderName, "provider", "", "Provider (claude-code, codex, opencode, or cursor); required for show, defaults to detected providers for add and all providers for remove")
	skillsShowCmd.Flags().StringVar(&skillsShowConfigDir, "config-dir", "", "Render the instructions for the backend bound to this Claude Code config dir (claude-code only)")
	rootCmd.AddCommand(skillsCmd)
	skillsCmd.AddCommand(skillsAddCmd)
	skillsCmd.AddCommand(skillsRemoveCmd)
	skillsCmd.AddCommand(skillsShowCmd)
}
