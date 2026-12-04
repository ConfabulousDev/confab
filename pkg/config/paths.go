package config

import "os"

// DisableLinkFromGitHubEnv is the environment variable to disable GitHub
// linking. When set to any non-empty value, GitHub linking (commits and
// PRs) is disabled.
const DisableLinkFromGitHubEnv = "CONFAB_DISABLE_LINK_FROM_GITHUB"

// IsLinkFromGitHubDisabled returns true if GitHub linking is disabled
// via environment variable.
func IsLinkFromGitHubDisabled() bool {
	return os.Getenv(DisableLinkFromGitHubEnv) != ""
}
