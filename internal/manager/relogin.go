package manager

import (
	"bytes"
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

var errConcurrentChange = errors.New("profile or credentials changed during sign-in, retry re-login")
var errIdentityMismatch = errors.New("sign in with the original account saved for this profile")
var ErrRenewedRestartFailed = errors.New("credential renewed, but the provider could not restart")
var ErrRenewalBlocked = errors.New("could not safely pause the provider for re-login")
var ErrSignInRouteChanged = errors.New("profile route changed during sign-in, retry re-login")

// Relogin stages a new sign-in away from the original home. No transaction,
// provider lock or daemon pause spans the interactive part of this operation.
func (m *Manager) Relogin(ctx context.Context, name string, deviceAuth bool, terminal Terminal) error {
	if !profileName.MatchString(name) {
		return errProfileName
	}
	r, err := m.lookup(m.db, name)
	if err != nil {
		return err
	}
	return m.relogin(ctx, r, deviceAuth, terminal)
}

// ReloginByID binds the sign-in to the selected dashboard row across renames.
func (m *Manager) ReloginByID(ctx context.Context, id string, deviceAuth bool, terminal Terminal) error {
	r, err := m.lookupID(m.db, id)
	if err != nil {
		return err
	}
	return m.relogin(ctx, r, deviceAuth, terminal)
}

// ReloginProfile keeps the result and any subsequent activation bound to
// the original profile even when another client reuses its name mid-login.
func (m *Manager) ReloginProfile(ctx context.Context, ref string, deviceAuth bool, terminal Terminal) (Profile, error) {
	name, id, err := splitProfileRef(ref)
	if err != nil {
		return Profile{}, err
	}
	var r record
	switch {
	case id != "":
		r, err = m.lookupID(m.db, id)
	case name != "":
		r, err = m.lookup(m.db, name)
	default:
		return Profile{}, errProfileName
	}
	if err != nil {
		return Profile{}, err
	}
	if err := m.relogin(ctx, r, deviceAuth, terminal); err != nil {
		return Profile{}, err
	}
	r, err = m.lookupID(m.db, r.ID)
	if err != nil {
		return Profile{}, err
	}
	return r.display(), nil
}

func (m *Manager) relogin(ctx context.Context, r record, deviceAuth bool, terminal Terminal) error {
	if worker, ok := m.provider.(provider.Worker); ok {
		if err := m.allowNativeNetwork(ctx, m.db, r.ID); err != nil {
			return err
		}
		return m.renewWorker(ctx, worker, r, deviceAuth, terminal)
	}
	adapter, ok := m.provider.(provider.Renewal)
	if !ok {
		return errors.New("this provider does not support re-login")
	}
	if err := adapter.CheckRenewalMode(r.AuthMode); err != nil {
		return err
	}
	// Avoid prompting for a new grant while a known check is running.
	// The final transaction checks again after the interactive sign-in.
	if r.busy(time.Now()) {
		return ErrProfileBusy
	}
	if len(r.identity) == 0 {
		return errors.New("no verified account identity saved for this profile, sign in under a new name")
	}
	// Native sign-in is normally blocked for an isolated profile. Codex has an
	// explicit routed sign-in path, so use the selected endpoint instead of
	// failing before its browser callback can be created. A direct fallback is
	// deliberately rejected to preserve the profile's kill-switch policy.
	route, err := m.ProxyRoute(ctx, r.ID)
	if err != nil {
		return err
	}
	if route.DirectFallback {
		return proxy.ErrProxyUnavailable
	}
	signIn := adapter.Login
	if route.Proxy != nil {
		proxied, ok := adapter.(provider.ProxiedSignIn)
		if !ok {
			return errors.New("this provider cannot perform re-login through the assigned proxy")
		}
		proxyURL, err := route.Proxy.NativeURL()
		if err != nil {
			return err
		}
		signIn = func(ctx context.Context, home string, deviceAuth bool, terminal provider.Terminal) error {
			return proxied.LoginWithProxy(ctx, home, deviceAuth, terminal, proxyURL)
		}
	}
	return m.reloginWithAdapter(ctx, r, deviceAuth, terminal, adapter, signIn, route)
}

type signInFunc func(context.Context, string, bool, provider.Terminal) error

func (m *Manager) reloginWithAdapter(ctx context.Context, r record, deviceAuth bool, terminal Terminal, adapter provider.Renewal, signIn signInFunc, route proxy.Route) error {
	previous, err := m.currentCredential(r)
	if err != nil {
		return err
	}
	// A missing or incomplete document can be repaired using the accepted
	// catalog identity. Never overwrite a different, valid active login.
	if info, err := m.provider.ParseCredentials(previous); err == nil && !m.matches(r, info) {
		return errors.New("the current login cannot be matched to the saved profile, leaving it unchanged")
	}

	staging, err := os.MkdirTemp(m.root, ".relogin-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if current, err := m.proxyRouteCurrent(ctx, m.db, route); err != nil || !current {
		return proxy.ErrProxyUnavailable
	}
	if err := signIn(ctx, staging, deviceAuth, terminal); err != nil {
		return err
	}
	fresh, err := m.currentCredential(m.newRecord(r.Name, staging))
	if err != nil {
		return err
	}
	info, err := m.provider.ParseCredentials(fresh)
	if err != nil {
		return fmt.Errorf("re-login did not produce a usable credential: %w", err)
	}
	if !m.matches(r, info) {
		return errIdentityMismatch
	}
	// Client logout or a missing working file can leave the only intact
	// document (including inactive sessions) in the private profile.
	base := previous
	if len(bytes.TrimSpace(base)) == 0 && r.storage != nil && r.storage.home != r.home {
		saved := r.storedRecord()
		backing, err := m.currentCredential(saved)
		if err != nil {
			return err
		}
		if backing != nil && !hmac.Equal(m.digest(backing), r.storage.digest) {
			return errConcurrentChange
		}
		base = backing
	}
	replacement, err := adapter.PrepareRenewal(base, fresh)
	if err != nil {
		return err
	}
	if len(replacement) > maxCredentialSize {
		return errors.New("renewed credential document would exceed the size limit")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.applyRenewal(ctx, adapter, r, previous, replacement, m.readInstallationID(staging), route)
}

func (m *Manager) matches(r record, info CredentialInfo) bool {
	return info.Mode == r.AuthMode && info.Identity != "" && hmac.Equal(r.identity, m.identityDigest(info.Identity))
}

// A nil slice denotes an absent credential.
func (m *Manager) currentCredential(r record) ([]byte, error) {
	if err := m.checkHome(r); err != nil {
		return nil, err
	}
	store, err := m.openCredentialStore(r.home)
	if err != nil {
		return nil, err
	}
	raw, err := readStoredCredential(r.credential, store)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return raw, err
}

func (m *Manager) unchanged(r record, previous []byte) error {
	current, err := m.currentCredential(r)
	if err != nil {
		return err
	}
	if (current == nil) != (previous == nil) || !bytes.Equal(current, previous) {
		return errConcurrentChange
	}
	return nil
}

// Serialize the final check and swap with other manager writes. The client also
// coordinates its own writers using a separate per-home credential lock.
func (m *Manager) applyRenewal(ctx context.Context, adapter provider.Renewal, original record, previous, replacement []byte, installationID string, route proxy.Route) (result error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return err
	}
	r, err := m.lookupID(tx, original.ID)
	if err != nil {
		return err
	}
	if r.ID != original.ID || r.home != original.home || r.credential != original.credential ||
		r.AuthMode != original.AuthMode || !hmac.Equal(r.identity, original.identity) {
		return errConcurrentChange
	}
	if current, err := m.proxyRouteCurrent(ctx, tx, route); err != nil || !current {
		return ErrSignInRouteChanged
	}
	if r.busy(time.Now()) {
		return ErrProfileBusy
	}
	if err := m.unchanged(r, previous); err != nil {
		return err
	}
	if err := adapter.CheckActivation(r.home, replacement); err != nil {
		return err
	}
	resume, err := adapter.PauseForRenewal(ctx, r.home)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRenewalBlocked, err)
	}
	defer func() {
		if err := resume(); err != nil {
			if result == nil {
				result = fmt.Errorf("%w: %w", ErrRenewedRestartFailed, err)
			} else {
				result = errors.Join(result, err)
			}
		}
	}()
	var changes credentialChanges
	defer func() { result = changes.finish(result) }()
	if err := changes.lock(adapter, r.home); err != nil {
		return fmt.Errorf("%w: %w", ErrRenewalBlocked, err)
	}

	info, err := m.provider.ParseCredentials(replacement)
	if err != nil || !m.matches(r, info) {
		return errIdentityMismatch
	}
	r.Status, r.CheckedAt, r.digest = "saved", time.Now().UTC(), m.digest(replacement)
	r.LastTokenRefresh, r.ExpiresAt = info.LastTokenRefresh, info.ExpiresAt
	if err := r.saveObservation(tx); err != nil {
		return err
	}
	if err := saveProfileInstallation(tx, r.ID, installationID); err != nil {
		return err
	}
	// A completed re-login always requires a new live check, even if the
	// provider returned the same grant and the digest trigger did not run.
	if _, err := tx.Exec("DELETE FROM live_checks WHERE profile_id=?", r.ID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM quota_snapshots WHERE profile_id=?", r.ID); err != nil {
		return err
	}
	if r.storage != nil {
		if err := m.savePrivateCopy(adapter, &changes, r, replacement); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE working_homes SET saved_digest=? WHERE profile_id=?", r.digest, r.ID); err != nil {
			return err
		}
	}
	if err := m.writeCredential(&changes, r, previous, replacement, func() error {
		if err := adapter.CheckActivation(r.home, replacement); err != nil {
			return err
		}
		if err := changes.checkPaused(adapter); err != nil {
			return err
		}
		if err := m.unchanged(r, previous); err != nil {
			return err
		}
		return ctx.Err()
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		if restoreErr := changes.rollback(); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return fmt.Errorf("catalog commit failed, previous credential restored: %w", err)
	}
	changes.committed = true
	return nil
}
