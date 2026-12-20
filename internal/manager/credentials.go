package manager

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"
)

// Reject links, special files and unbounded documents before parsing or copying.
func readRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrInvalidCredentials
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, current) {
		return nil, errors.New("credential file changed while opening, retry")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, ErrInvalidCredentials
	}
	return raw, nil
}

const maxCredentialSize = 1 << 20

func readCredentialFile(path string) ([]byte, error) {
	return readRegularFile(path, maxCredentialSize)
}

func (m *Manager) digest(raw []byte) []byte {
	mac := hmac.New(sha256.New, m.key)
	mac.Write(raw)
	return mac.Sum(nil)
}

func (m *Manager) identityDigest(identity string) []byte {
	if identity == "" {
		return nil
	}
	return m.digest([]byte("identity\x00" + m.provider.ID() + "\x00" + identity))
}

func (m *Manager) checkHome(r record) error {
	home, err := os.Lstat(r.home)
	if err != nil {
		return err
	}
	if !home.IsDir() || r.credential != m.provider.CredentialPath(r.home) {
		return fmt.Errorf("invalid profile home or credential path: %w", ErrInvalidCredentials)
	}
	return nil
}

// observe updates the check result even on failure. Keep the last accepted
// digests and token times together until the original identity is seen again.
func (m *Manager) observe(r *record) error {
	_, err := m.inspect(r)
	return err
}

// Return exactly the bytes whose digest and identity were checked. A second
// read before a provider request could accidentally use a different login.
func (m *Manager) inspect(r *record) ([]byte, error) {
	previousStatus, previousDigest := r.Status, r.digest
	defer func() {
		if r.Status != previousStatus || !hmac.Equal(r.digest, previousDigest) {
			r.Live, r.Quota, r.Relay = nil, nil, nil
		}
	}()
	r.CheckedAt = time.Now().UTC()
	if err := m.checkHome(*r); err != nil {
		return nil, r.fileError(err)
	}
	store, err := m.openCredentialStore(r.home)
	if err != nil {
		r.Status = "storage_error"
		return nil, err
	}
	raw, err := readStoredCredential(r.credential, store)
	if err != nil {
		if store != nil && !errors.Is(err, fs.ErrNotExist) {
			r.Status = "storage_error"
			return nil, err
		}
		return nil, r.fileError(err)
	}
	info, err := m.provider.ParseCredentials(raw)
	if err != nil {
		return nil, r.fileError(err)
	}
	digest := m.digest(raw)
	identity := m.identityDigest(info.Identity)
	if len(r.digest) != 0 && !hmac.Equal(digest, r.digest) {
		if len(identity) == 0 || !hmac.Equal(identity, r.identity) || info.Mode != r.AuthMode {
			r.Status = "changed"
			return nil, errors.New("credential file changed and the original account could not be confirmed")
		}
	}
	r.digest, r.identity = digest, identity
	r.Status, r.AuthMode = "saved", info.Mode
	r.LastTokenRefresh, r.ExpiresAt = info.LastTokenRefresh, info.ExpiresAt
	return raw, nil
}

func (r *record) fileError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.Status = "missing"
	case errors.Is(err, ErrInvalidCredentials):
		r.Status = "invalid"
	default:
		r.Status = "unreadable"
	}
	return fmt.Errorf("credentials: %w", err)
}
