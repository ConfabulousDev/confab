package cmd

import (
	"errors"
	"fmt"

	"github.com/ConfabulousDev/confab/pkg/config"
	confabhttp "github.com/ConfabulousDev/confab/pkg/http"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/ConfabulousDev/confab/pkg/utils"
)

// newAuthedClient builds an authenticated client against the default/top-level
// binding. It is the unchanged no-flag path: a thin wrapper over
// newAuthedClientForBinding with the default binding.
func newAuthedClient() (*confabhttp.Client, error) {
	return newAuthedClientForBinding(config.Binding{IsDefault: true})
}

// newAuthedClientForBinding builds an authenticated client against a specific
// (provider, config-dir) binding (kata hpec). For the default binding this is
// byte-identical to the old default path; for a non-default binding with no
// stored credentials it surfaces config.ErrNoBinding (never falls back to the
// default backend — leak-free).
func newAuthedClientForBinding(b config.Binding) (*confabhttp.Client, error) {
	cfg, err := config.EnsureAuthenticatedFor(b)
	if err != nil {
		return nil, err
	}

	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP client: %w", err)
	}
	return client, nil
}

// resolveProviderTarget is the one place the --provider/--config-dir flag pair
// is validated (kata r50m). A config dir is provider-specific, so --config-dir
// without --provider is an error. Otherwise it returns
// provider.GetWithDir(name, dir), which rejects an unknown name and a provider
// that cannot use a custom config dir yet. With both flags empty it returns a
// nil provider; callers that require a provider must check for that.
//
// The backend binding is a separate provider.BindingFor(p.Name(), dir) call so
// setup can create the dir in between (kata hpec).
func resolveProviderTarget(providerName, configDir string) (provider.Provider, error) {
	if providerName == "" {
		if configDir != "" {
			return nil, errors.New("--config-dir requires --provider (a config dir is provider-specific)")
		}
		return nil, nil
	}
	return provider.GetWithDir(providerName, configDir)
}

// clientForFlags resolves the authenticated client for the retrieval commands'
// shared --provider/--config-dir flags. With both empty it takes the default
// binding; otherwise it validates the flags via resolveProviderTarget and
// authenticates against the backend bound to that (provider, config dir).
func clientForFlags(providerName, configDir string) (*confabhttp.Client, error) {
	p, err := resolveProviderTarget(providerName, configDir)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return newAuthedClient()
	}
	client, err := newAuthedClientForBinding(provider.BindingFor(p.Name(), configDir))
	if err != nil {
		return nil, withSetupHint(err, p.Name(), configDir)
	}
	return client, nil
}

// withSetupHint annotates a config.ErrNoBinding with the exact `confab setup`
// command that would create the missing (provider, config-dir) binding, and
// passes any other error through unchanged. Shared by the retrieval commands
// (clientForFlags) and save (resolveSaveContext) so the hint copy stays in sync.
func withSetupHint(err error, providerName, configDir string) error {
	if errors.Is(err, config.ErrNoBinding) {
		return fmt.Errorf("%w: run 'confab setup --provider %s --config-dir %s' first",
			err, providerName, configDir)
	}
	return err
}

func translateSessionErr(err error, action string) error {
	if errors.Is(err, confabhttp.ErrSessionNotFound) {
		return fmt.Errorf("session not found")
	}
	return fmt.Errorf("failed to %s: %w", action, err)
}
