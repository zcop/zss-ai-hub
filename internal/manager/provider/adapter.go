// Package provider defines the boundary between the account manager and a
// native client. Adapters implement only the capabilities they support.
// This package has no catalog, service, UI or concrete provider dependencies.
package provider

import (
	"context"
	"errors"
	"io"
	"time"
)

// Adapter is the minimum needed to catalog a file-backed profile. Its ID
// is a stable directory name and settings prefix. Sign-in and launch are
// independent capabilities.
type Adapter interface {
	ID() string
	DefaultHome() (string, error)
	CredentialPath(home string) string
	CheckStorage(home string) error
	ParseCredentials(raw []byte) (CredentialInfo, error)
}

var ErrInvalidCredentials = errors.New("invalid or unsupported profile credentials")

// CredentialInfo is transient. Only a keyed digest of Identity may be saved.
type CredentialInfo struct {
	Mode             string
	Identity         string
	LastTokenRefresh *time.Time
	ExpiresAt        *time.Time
}

// Terminal connects an interactive provider command to the caller.
type Terminal struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type FileImporter interface {
	StageCredentials(ctx context.Context, home string, raw []byte) error
}

type SignIn interface {
	Login(ctx context.Context, home string, deviceAuth bool, terminal Terminal) error
}

// ProxiedSignIn is an optional sign-in path for providers whose native
// browser/device flow can honor an explicit outbound proxy. The manager only
// supplies a route that was selected and validated for the profile. Providers
// that cannot enforce the route should omit this capability.
type ProxiedSignIn interface {
	LoginWithProxy(ctx context.Context, home string, deviceAuth bool, terminal Terminal, proxyURL string) error
}

type Launcher interface {
	Launch(ctx context.Context, home string, args []string, terminal Terminal) error
}
