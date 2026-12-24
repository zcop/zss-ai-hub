package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"time"
)

// RetryRelayQuota is only for a confirmed quota rejection before streaming.
// Record the rejection and decide on one replacement under the catalog writer
// lock. Verify the replacement's route separately, after releasing that lock.
func (m *Manager) RetryRelayQuota(ctx context.Context, target RelayBinding, started time.Time, retry *time.Time) (RelayGrant, error) {
	if !target.validRequestStart(started) {
		return RelayGrant{}, ErrUsageDiscarded
	}
	replacement, _, err := m.selectRelayRetry(ctx, target, started, retry, time.Time{})
	if err != nil {
		return RelayGrant{}, err
	}
	return m.relayGrant(ctx, replacement)
}

type relayRetry struct {
	original       RelayBinding
	started        time.Time
	id             string
	digest         []byte
	policy         SwitchPolicy
	confirmedUntil time.Time
	status         int
	requireProxy   bool
}

func (m *Manager) relayQuotaAllowed(tx *sql.Tx) bool {
	policy, err := m.readPolicy(tx)
	return err == nil && policy.Mode == "auto" && !policy.QuotaPaused
}

func (m *Manager) selectRelayRetry(ctx context.Context, target RelayBinding, started time.Time, retry *time.Time, confirmedUntil time.Time) (*relayRetry, bool, error) {
	if m.relayRetry == nil { // A read-only catalog cannot authorize retries.
		return nil, false, ErrUsageDiscarded
	}
	// One worker owns the relay. A second rejection can arrive while the
	// first has released SQLite to check a reset standby. Wait for that
	// decision, then independently verify the direct switch for this request.
	select {
	case m.relayRetry <- struct{}{}:
		defer func() { <-m.relayRetry }()
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	var reset relayReset
	next, confirmed, err := m.tryRelayRetry(ctx, target, started, retry, confirmedUntil, &reset)
	if err == nil && len(reset.profiles) > 0 {
		// The rejection is already durable. Never perform a usage request
		// under the catalog lock or let a refresh itself switch accounts.
		m.refreshRelayStandbys(ctx, target, reset, confirmedUntil)
		next, _, err = m.tryRelayRetry(ctx, target, started, retry, confirmedUntil, &reset)
	}
	return next, confirmed, err
}

func (m *Manager) tryRelayRetry(ctx context.Context, target RelayBinding, started time.Time, retry *time.Time, confirmedUntil time.Time, reset *relayReset) (*relayRetry, bool, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	current, err := m.active(tx)
	if err != nil {
		return nil, false, err
	}
	activation, err := m.relayActivation(tx)
	if err != nil {
		return nil, false, err
	}
	policy, policyErr := m.readPolicy(tx)
	retryAllowed := policyErr == nil && policy.Mode == "auto" && !policy.QuotaPaused &&
		target.AllowsQuotaRetry() && m.relayActive()
	// A live probe must still concern the current selection. Only a direct
	// upstream rejection can follow a switch made by a different request.
	if !confirmedUntil.IsZero() && (activation != target.activation || !confirmedUntil.After(time.Now()) || !retryAllowed) {
		return nil, false, ErrUsageDiscarded
	}
	confirmed := false
	if !reset.rejected.IsZero() {
		if !retryAllowed || policy != reset.policy || !reset.current(target, current, activation) {
			return nil, false, ErrUsageDiscarded
		}
		if _, err := m.validatedSnapshot(current); err != nil {
			return nil, false, ErrUsageDiscarded
		}
		confirmed = true
	} else if activation == target.activation {
		if !target.accepts(current, activation, started) {
			return nil, false, ErrUsageDiscarded
		}
		if _, err := m.validatedSnapshot(current); err != nil {
			return nil, false, ErrUsageDiscarded
		}
		if !confirmedUntil.IsZero() && !confirmedUntil.After(time.Now()) {
			return nil, false, ErrUsageDiscarded
		}
		if err := saveRelayResult(tx, &current, target.quotaRejection(retry)); err != nil {
			return nil, false, err
		}
		confirmed = true
	}
	if policyErr != nil {
		return nil, confirmed, errors.Join(policyErr, tx.Commit())
	}
	now := time.Now()
	if !retryAllowed ||
		!current.relayLoginValid(m.provider, now) || current.canLaunch() != nil || current.busy(now) || current.familyHeld(current.PrimaryFamily(), now) {
		return nil, confirmed, errors.Join(ErrProfileUnavailable, tx.Commit())
	}
	requireProxy, err := m.retryNeedsProxy(ctx, tx, target, policy)
	if err != nil {
		return nil, confirmed, errors.Join(err, tx.Commit())
	}
	if activation != target.activation {
		// Another request may already have switched. Only validate the
		// existing selection in relayGrant. Never rotate a second time.
		return &relayRetry{original: target, started: started, id: current.ID, digest: current.digest, policy: policy, status: 429, requireProxy: requireProxy}, confirmed, nil
	}

	candidates, err := m.records(tx, false)
	if err != nil {
		return nil, confirmed, errors.Join(err, tx.Commit())
	}
	for i, r := range candidates {
		if !r.relayLoginValid(m.provider, now) {
			candidates[i].Enabled = false
		}
	}
	next, err := m.chooseStandbyFrom(ctx, tx, candidates, current.Name, policy, "", requireProxy)
	if err == nil && next.ID == "" && reset.rejected.IsZero() {
		// The reset check stops at the first usable standby. Try priority
		// profiles first without probing any extra accounts.
		var ordinary []string
		for _, r := range candidates {
			if m.resetStandbyDue(r, now) {
				ok, checkErr := m.proxyStandbyEligible(ctx, tx, r.ID, true, requireProxy)
				if checkErr != nil {
					return nil, confirmed, errors.Join(checkErr, tx.Commit())
				}
				if ok && r.Priority {
					reset.profiles = append(reset.profiles, r.ID)
				} else if ok {
					ordinary = append(ordinary, r.ID)
				}
			}
		}
		reset.profiles = append(reset.profiles, ordinary...)
		if len(reset.profiles) > 0 {
			reset.rejected, reset.policy = current.Relay.CheckedAt, policy
			return nil, confirmed, tx.Commit()
		}
	}
	if err != nil || next.ID == "" {
		return nil, confirmed, errors.Join(ErrProfileUnavailable, err, tx.Commit())
	}
	if !confirmedUntil.IsZero() && !confirmedUntil.After(time.Now()) {
		return nil, confirmed, errors.Join(ErrUsageDiscarded, tx.Commit())
	}
	// Activation owns the commit. If it fails, undo any changes it made
	// to the selection but preserve the upstream failure and retry deadline.
	if _, err := tx.Exec("SAVEPOINT relay_retry"); err != nil {
		return nil, confirmed, errors.Join(err, tx.Commit())
	}
	if err := m.activate(ctx, tx, &next, "quota_retry", activationOptions{requireReady: true, relayOnly: true}); err != nil {
		if _, rollbackErr := tx.Exec("ROLLBACK TO relay_retry"); rollbackErr != nil {
			return nil, confirmed, errors.Join(err, rollbackErr)
		}
		return nil, confirmed, errors.Join(err, tx.Commit())
	}
	return &relayRetry{
		original: target, started: started, id: next.ID, digest: next.digest,
		policy: policy, status: 429, confirmedUntil: confirmedUntil, requireProxy: requireProxy,
	}, confirmed, nil
}

// Called before and after the routing RPC. The latest switch for this provider
// must also be the first since the request was sent, even if other providers
// have inserted history rows in between.
func (m *Manager) validateRelayRetry(tx *sql.Tx, retry *relayRetry, current record, activation int64) error {
	now := time.Now()
	if current.ID != retry.id || !hmac.Equal(current.digest, retry.digest) ||
		!current.relayLoginValid(m.provider, now) || !m.relayActive() ||
		(!retry.confirmedUntil.IsZero() && !retry.confirmedUntil.After(now)) {
		return ErrUsageDiscarded
	}
	policy, err := m.readPolicy(tx)
	if err != nil || policy != retry.policy || !current.eligibleForSelection(policy, now) {
		return ErrUsageDiscarded
	}
	var reason string
	switch retry.status {
	case 401:
		reason = "relay_auth_retry"
	case 429:
		reason = "relay_quota_retry"
	default:
		if !retry.original.AllowsGatewayRetry(retry.status) {
			return ErrUsageDiscarded
		}
		reason = "relay_refresh_failures"
	}
	var switched time.Time
	err = tx.QueryRow(`SELECT switched_at FROM switch_history
		WHERE provider=? AND id=? AND previous_id=? AND profile_id=? AND reason=?
		AND id=(SELECT min(id) FROM switch_history WHERE provider=? AND id>?)`,
		m.provider.ID(), activation, retry.original.ID, current.ID, reason, m.provider.ID(), retry.original.activation).Scan(&switched)
	if err != nil || switched.Before(retry.started) {
		return ErrUsageDiscarded
	}
	previous, err := m.lookupID(tx, retry.original.ID)
	if err != nil || previous.canLaunch() != nil || previous.familyHeld(previous.PrimaryFamily(), now) ||
		!hmac.Equal(previous.digest, retry.original.digest) {
		return ErrUsageDiscarded
	}
	switch retry.status {
	case 401:
		// Expiry is a valid reason for authentication failover.
		if !previous.authRejected() {
			return ErrUsageDiscarded
		}
	case 429:
		if !previous.relayLoginValid(m.provider, now) || previous.Relay == nil ||
			previous.Relay.Health != RelayQuotaExhausted || previous.Relay.HTTPStatus != 429 || !previous.relayWaiting(now) {
			return ErrUsageDiscarded
		}
	default:
		if !previous.relayLoginValid(m.provider, now) || previous.Relay == nil ||
			previous.Relay.Health != "unavailable" || previous.Relay.HTTPStatus != retry.status ||
			previous.Relay.CheckedAt.Before(retry.started) || previous.Relay.CheckedAt.After(switched) {
			return ErrUsageDiscarded
		}
	}
	if _, err := m.validatedSnapshot(previous); err != nil {
		return ErrUsageDiscarded
	}
	return nil
}
