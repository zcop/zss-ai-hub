package manager

import (
	"context"
	"errors"
	"io"

	"zss.local/zai/internal/manager/provider"
)

// LoginAPIKey accepts a private stream so the key never becomes a CLI argument.
func (m *Manager) LoginAPIKey(ctx context.Context, name string, in io.Reader) error {
	_, err := m.LoginAPIKeyProfile(ctx, name, in)
	return err
}

// LoginAPIKeyProfile returns the registration to use for optional activation.
func (m *Manager) LoginAPIKeyProfile(ctx context.Context, name string, in io.Reader) (Profile, error) {
	adapter, ok := m.provider.(provider.APIKeySignIn)
	if !ok {
		return Profile{}, errors.New("this provider does not support API key sign-in")
	}
	if err := m.available(name); err != nil {
		return Profile{}, err
	}
	return m.stage(ctx, name, "", nil, func(home string) error { return adapter.LoginAPIKey(ctx, home, in) })
}
