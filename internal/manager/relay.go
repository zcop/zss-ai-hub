package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

// A grant is transient and bound to one request. Never persist or format it.
type RelayGrant struct {
	digest            []byte
	activation        int64
	quotaRetryAllowed bool
	authRetryAllowed  bool
	gatewayThreshold  int
	profileFailover   bool
	retry             *relayRetry
	revalidate        bool
	egress            proxy.Route
	ProfileID         string `json:"-"`
	provider.RelayCredential
}

func (RelayGrant) String() string   { return "[private relay grant]" }
func (RelayGrant) GoString() string { return "[private relay grant]" }

// ForReconnect preserves the original route and requires a fresh check of
// the active selection and credentials before probing or sending again.
func (g RelayGrant) ForReconnect() RelayGrant {
	g.revalidate = true
	return g
}

// Check an adapter's login modes separately from the manager's identity
// binding. The latter is mandatory even when a mode is supported.
func (r record) hasRelayIdentity(adapter Provider) bool {
	relay, ok := adapter.(provider.Relay)
	return ok && len(r.identity) != 0 && relay.SupportsRelayAuth(r.AuthMode)
}

func (r record) relayLoginValid(adapter Provider, now time.Time) bool {
	return r.Status == "saved" && r.hasRelayIdentity(adapter) &&
		(r.ExpiresAt == nil || r.ExpiresAt.After(now))
}

// The physical owner in working_homes stays unchanged for the entire relay
// session. Store the previous selection once so a stop never swaps credentials.
func (m *Manager) activateRelay(tx *sql.Tx, target *record, reason string) error {
	if reason == "launch" {
		return errors.New("relay is running, use zai launch " + m.provider.ID() + " --relay or stop the relay first")
	}
	if !target.hasRelayIdentity(m.provider) {
		return errors.New("relay requires a supported login with a verified identity")
	}
	if _, err := m.validatedSnapshot(*target); err != nil {
		return err
	}
	if ready, err := m.proxyReady(context.Background(), tx, target.ID); err != nil {
		return err
	} else if !ready {
		// A proxy-required profile remains blocked by the kill switch. When
		// direct fallback is explicitly enabled, admission may continue and
		// ProxyRoute will bind the relay turn to the system network instead.
		fallback, fallbackErr := m.proxyFallbackAllowed(context.Background(), tx)
		if fallbackErr != nil || !fallback {
			return proxy.ErrProxyUnavailable
		}
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES (?,COALESCE((SELECT profile_id FROM active_profiles WHERE provider=?),''))`, m.provider.ID()+".before_relay", m.provider.ID())
	if err != nil {
		return err
	}
	if err = m.selectProfile(tx, target.ID, "relay_"+reason); err != nil {
		return err
	}
	return tx.Commit()
}

// ResumeStandalone restores only the selection, preserving current native
// credentials. Release the service lease inside the catalog write transaction.
func (m *Manager) ResumeStandalone(ctx context.Context, unlock func() error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if unlock == nil && m.relayRunning != nil {
		running, err := m.relayRunning(m.root)
		if err != nil {
			return err
		}
		if running {
			return nil
		}
	}
	key := m.provider.ID() + ".before_relay"
	var previous string
	err = tx.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&previous)
	if err == nil {
		if previous != "" {
			r, err := m.lookupID(tx, previous)
			if err != nil && !errors.Is(err, ErrProfileUnavailable) {
				return err
			}
			if !r.Enabled {
				previous = ""
			}
		}
		if err = m.selectProfile(tx, previous, "relay_stopped"); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM settings WHERE key=?", key); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if unlock != nil {
		if err := unlock(); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Recover an abandoned relay selection after a killed worker. The service
// check repeats under the writer lock to coordinate a concurrent restart.
func (m *Manager) RecoverRelay(ctx context.Context) error {
	var pending bool
	if err := m.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)", m.provider.ID()+".before_relay").Scan(&pending); err != nil {
		return err
	}
	if !pending || m.relayActive() {
		return nil
	}
	return m.ResumeStandalone(ctx, nil)
}

// Resolve the identity twice around the provider RPC. Do not hold a database
// transaction across that call or substitute a different user mid-request.
func (m *Manager) RelayGrant(ctx context.Context) (RelayGrant, error) {
	return m.relayGrant(ctx, nil)
}

func (m *Manager) relayActivation(tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRow("SELECT COALESCE(max(id),0) FROM switch_history WHERE provider=?", m.provider.ID()).Scan(&id)
	return id, err
}

func (m *Manager) relaySelection(tx *sql.Tx, retry *relayRetry) (record, int64, error) {
	r, err := m.active(tx)
	if err != nil || r.canLaunch() != nil {
		return record{}, 0, errors.New("no usable active relay profile")
	}
	activation, err := m.relayActivation(tx)
	if err != nil {
		return record{}, 0, err
	}
	if retry != nil {
		if err := m.validateRelayRetry(tx, retry, r, activation); err != nil {
			return record{}, 0, err
		}
	}
	return r, activation, nil
}

func (m *Manager) relayGrant(ctx context.Context, retry *relayRetry) (RelayGrant, error) {
	var empty RelayGrant
	adapter, ok := m.provider.(provider.Relay)
	if !ok {
		return empty, errors.New("relay credentials unsupported")
	}
	var binding RelayBinding
	allowQuota := retry == nil
	allowAuto := retry == nil
	gatewayThreshold := 1
	allowProfile := true
	for attempt := 0; attempt < 2; attempt++ {
		tx, err := m.db.BeginTx(ctx, nil)
		if err != nil {
			return empty, err
		}
		r, activation, err := m.relaySelection(tx, retry)
		if err != nil {
			tx.Rollback()
			return empty, err
		}
		if attempt > 0 && (binding.ID != r.ID || binding.activation != activation) {
			tx.Rollback()
			return empty, ErrUsageDiscarded
		}
		// Enabling automatic selection later cannot authorize a request
		// admitted in manual mode or while quota switching was paused.
		policy, policyErr := m.readPolicy(tx)
		allowAuto = allowAuto && policyErr == nil && policy.Mode == "auto"
		allowQuota = allowQuota && allowAuto && !policy.QuotaPaused
		gatewayThreshold = policy.gatewayRetryThreshold(gatewayThreshold, allowAuto)
		allowProfile = allowProfile && policyErr == nil && policy.ProxyFailover == ProxyFailoverProfile
		raw, readErr := m.inspect(&r)
		if err := r.saveObservation(tx); err != nil {
			tx.Rollback()
			return empty, err
		}
		binding = RelayBinding{ID: r.ID, digest: r.digest, activation: activation,
			quotaRetryAllowed: allowQuota, authRetryAllowed: allowAuto, gatewayThreshold: gatewayThreshold, profileFailover: allowProfile}
		checkAuth := r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now()) || r.Live != nil && r.Live.HTTPStatus == 401
		if checkAuth {
			// Cached rejections precede workspace discovery. Remember the
			// assignment across the usage check even if the proxy is offline.
			binding.proxyRequired, err = m.requiredProxy(ctx, tx, r.ID)
			if err != nil {
				tx.Rollback()
				return empty, err
			}
		}
		if err := tx.Commit(); err != nil {
			return empty, err
		}
		if readErr != nil || !r.hasRelayIdentity(m.provider) {
			return empty, ErrInvalidCredentials
		}
		if retry != nil && !hmac.Equal(retry.digest, r.digest) {
			return empty, ErrUsageDiscarded
		}
		if checkAuth {
			if r.Live != nil && r.Live.RetryAt != nil && r.Live.RetryAt.After(time.Now()) {
				return empty, errors.New("relay login retry is delayed by the provider")
			}
			if retry != nil || attempt != 0 {
				return empty, errors.New("relay login requires re-authentication")
			}
			checked, checkErr := m.CheckUsageByID(ctx, r.ID)
			if checkErr != nil {
				if r.Live != nil && r.Live.HTTPStatus == 401 {
					return m.failoverRelayAuth(ctx, binding, time.Now().UTC(), false)
				}
				return empty, checkErr
			}
			if checked.Health == "auth_required" || checked.Health == "refresh_failed" || checked.Live != nil && checked.Live.HTTPStatus == 401 {
				return m.failoverRelayAuth(ctx, binding, time.Now().UTC(), false)
			}
			continue
		}
		return m.routeRelayGrant(ctx, adapter, r, raw, binding, retry)
	}
	return empty, ErrInvalidCredentials
}

func (m *Manager) routeRelayGrant(ctx context.Context, adapter provider.Relay, r record, raw []byte, binding RelayBinding, retry *relayRetry) (RelayGrant, error) {
	route, err := m.ProxyRoute(ctx, r.ID)
	if err != nil {
		return RelayGrant{}, err
	}
	if retry != nil && route.Proxy == nil {
		if err := m.validateDirectRetry(ctx, m.db, retry); err != nil {
			return RelayGrant{}, err
		}
	}
	binding.egress = route
	binding.proxyRequired = route.Proxy != nil || route.DirectFallback
	started := time.Now().UTC()
	credential, err := m.relayCredential(ctx, adapter, r, raw, route)
	if err != nil {
		if proxyRequestFailed(err) {
			return RelayGrant{}, err
		}
		if proxy.ConnectionLost(err) {
			return RelayGrant{}, proxy.ErrUpstreamUnavailable
		}
		// A local routing failure carries no upstream HTTP status.
		if ctx.Err() == nil {
			_ = m.recordRelay(ctx, binding, UsageResult{Health: "route_error"}, started)
		}
		return RelayGrant{}, errors.New("could not verify the relay workspace")
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RelayGrant{}, err
	}
	defer tx.Rollback()
	current, activation, err := m.relaySelection(tx, retry)
	if err != nil || activation != binding.activation || current.ID != r.ID || current.home != r.home ||
		!hmac.Equal(current.digest, r.digest) || m.unchanged(current, raw) != nil {
		return RelayGrant{}, errors.New("relay selection changed during verification")
	}
	if valid, err := m.proxyRouteCurrent(ctx, tx, route); err != nil || !valid {
		return RelayGrant{}, proxy.ErrProxyUnavailable
	}
	if retry != nil && route.Proxy == nil {
		if err := m.validateDirectRetry(ctx, tx, retry); err != nil {
			return RelayGrant{}, err
		}
	}
	installationID, err := m.profileInstallationID(tx, current.ID)
	if err != nil {
		return RelayGrant{}, errors.New("could not read the profile installation ID")
	}
	credential.InstallationID = installationID
	policy, policyErr := m.readPolicy(tx)
	allowAuto := policyErr == nil && policy.Mode == "auto"
	return RelayGrant{
		ProfileID: r.ID, RelayCredential: credential,
		digest: r.digest, activation: activation, egress: route,
		quotaRetryAllowed: binding.quotaRetryAllowed && allowAuto && !policy.QuotaPaused,
		authRetryAllowed:  binding.authRetryAllowed && allowAuto,
		gatewayThreshold:  policy.gatewayRetryThreshold(binding.gatewayThreshold, allowAuto),
		profileFailover:   binding.profileFailover && policyErr == nil && policy.ProxyFailover == ProxyFailoverProfile,
		retry:             retry,
	}, nil
}
