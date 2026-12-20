package provider

import (
	"context"
	"io"
	"time"
)

type APIKeySignIn interface {
	LoginAPIKey(context.Context, string, io.Reader) error
}

// CredentialStore is a provider's non-file storage for a working home.
// Implementations validate storage before each operation and return
// fs.ErrNotExist when no credential is registered.
type CredentialStore interface {
	Read() ([]byte, error)
	Replace(previous, replacement []byte) error
}

type StoreOpener interface {
	// A nil store indicates that verified file storage is selected.
	OpenCredentialStore(home string) (CredentialStore, error)
}

// Keep all locks until the catalog commit or rollback of the file changes.
// Captures are written and verified before the working file is ever touched.
type CredentialLocker interface {
	CheckCapture(home string, raw []byte) error
	LockCredentials(home string) (io.Closer, error)
	CheckPaused(home string) error
}

type Activation interface {
	CredentialLocker
	CheckActivation(home string, raw []byte) error
	PrepareProfileHome(home string) error
	PauseForRenewal(ctx context.Context, home string) (func() error, error)
}

// File replacement is optional. Each provider defines how to validate a
// renewal, preserve any other saved logins and coordinate with its client.
type Renewal interface {
	SignIn
	CredentialLocker
	CheckActivation(home string, raw []byte) error
	CheckRenewalMode(mode string) error
	PrepareRenewal(previous, fresh []byte) ([]byte, error)
	PauseForRenewal(ctx context.Context, home string) (resume func() error, err error)
}

type SessionRefresher interface {
	RefreshSession(ctx context.Context, home string, expected []byte) error
}

type Installation interface {
	InstallationIDPath(home string) string
	ParseInstallationID(raw []byte) string
}

// AccountIdentity is opt-in. Never include these personal details in ordinary
// profile listings, logs, or catalog observations.
type AccountIdentity struct {
	ID          string     `json:"id"`
	Provider    string     `json:"provider"`
	Name        string     `json:"name"`
	Active      bool       `json:"active"`
	AuthMode    string     `json:"auth_mode"`
	Email       string     `json:"email,omitempty"`
	WorkspaceID string     `json:"workspace_id,omitempty"`
	UserID      string     `json:"user_id,omitempty"`
	Plan        string     `json:"plan,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

type Identity interface {
	ParseIdentity(raw []byte, mode string) (AccountIdentity, error)
}
