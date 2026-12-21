package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// RetryRelayAuth handles an upstream 401 before streaming. It uses the normal
// usage lease and asks the client to refresh the same profile's own session.
func (m *Manager) RetryRelayAuth(ctx context.Context, rejected RelayGrant, started time.Time) (RelayGrant, error) {
	target := rejected.Binding()
	if target.ID == "" || len(target.digest) == 0 || started.IsZero() || started.After(time.Now()) {
		return RelayGrant{}, ErrUsageDiscarded
	}
	refresher, renewable := m.provider.(provider.SessionRefresher)
	adapter, routable := m.provider.(provider.Relay)
	if !renewable || !routable {
		return RelayGrant{}, errors.New("relay login renewal is unsupported")
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	failure := UsageResult{Health: "auth_required", HTTPStatus: 401}
	job, err := m.claimUsage(ctx, "", target.ID, func(tx *sql.Tx, r record) error {
		activation, err := m.relayActivation(tx)
		if err != nil {
			return err
		}
		if !m.relayActive() || !target.accepts(r, activation, started) || r.canLaunch() != nil ||
			!r.hasRelayIdentity(m.provider) {
			return ErrUsageDiscarded
		}
		if err := m.allowNativeNetwork(ctx, tx, r.ID); err != nil {
			return err
		}
		return saveRelayResult(tx, &r, failure)
	})
	if err != nil {
		return RelayGrant{}, err
	}
	clearJob := func() {
		_, _ = m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", target.ID, job.token)
	}
	defer clearJob()
	if job.raw == nil {
		return RelayGrant{}, ErrInvalidCredentials
	}
	if hmac.Equal(job.record.digest, target.digest) && m.jobActive(ctx, job) && m.unchanged(job.record, job.raw) == nil {
		// A provider can commit a valid rotation and then lose the response.
		// Recheck the file before deciding whether renewal succeeded.
		// RefreshSession may report a lost response after it has already
		// written the rotated credential. The snapshot below is authoritative.
		_ = refresher.RefreshSession(ctx, job.record.home, job.raw)
	}
	r, raw, err := m.relayRenewalSnapshot(ctx, target, job)
	if err != nil {
		clearJob()
		return m.failoverRelayAuth(ctx, target, started)
	}
	binding := RelayBinding{ID: r.ID, activation: target.activation, digest: r.digest}
	grant, err := m.routeRelayGrant(ctx, adapter, r, raw, binding, nil)
	if err != nil {
		return RelayGrant{}, err
	}
	if grant.WorkspaceID != rejected.WorkspaceID || grant.AccessToken == "" || grant.AccessToken == rejected.AccessToken {
		// A metadata-only change cannot make a rejected OAuth token valid.
		_ = m.recordRelay(ctx, binding, failure, time.Now().UTC())
		clearJob()
		return m.failoverRelayAuth(ctx, target, started)
	}
	return grant, nil
}

// failoverRelayAuth handles a live OAuth rejection after the same-profile
// renewal path has failed. It is deliberately independent of the external
// invalid-auth reporting switch. A relay request already has provider
// evidence, and retrying one healthy standby is safer than returning a local
// 503 while leaving the rejected login active.
func (m *Manager) failoverRelayAuth(ctx context.Context, target RelayBinding, started time.Time) (RelayGrant, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return RelayGrant{}, err
	}
	defer tx.Rollback()
	current, err := m.active(tx)
	if err != nil {
		return RelayGrant{}, err
	}
	activation, err := m.relayActivation(tx)
	// The failed request is recorded before this method runs, so its Live and
	// Relay timestamps can be newer than the request start. Verify the stable
	// active binding instead of using accepts, which intentionally rejects any
	// post-request observation for ordinary report paths.
	if err != nil || current.ID != target.ID || !current.Active || !current.Enabled ||
		target.activation != activation || len(target.digest) == 0 || !hmac.Equal(target.digest, current.digest) {
		return RelayGrant{}, ErrUsageDiscarded
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return RelayGrant{}, err
	}
	if policy.Mode != "auto" || current.canLaunch() != nil || current.busy(time.Now()) {
		return RelayGrant{}, ErrProfileUnavailable
	}
	candidates, err := m.records(tx, false)
	if err != nil {
		return RelayGrant{}, err
	}
	for i, candidate := range candidates {
		if !candidate.relayLoginValid(m.provider, time.Now()) {
			candidates[i].Enabled = false
		}
	}
	next, err := m.chooseStandbyFrom(ctx, tx, candidates, current.Name, policy, "", target.standbyNeedsProxy(policy))
	if err != nil {
		return RelayGrant{}, err
	}
	if next.ID == "" {
		return RelayGrant{}, ErrProfileUnavailable
	}
	if err := m.activate(ctx, tx, &next, "auth_retry", activationOptions{requireReady: true, relayOnly: true, source: &current}); err != nil {
		return RelayGrant{}, err
	}
	// activateRelay commits the transaction while preserving the relay lease.
	// The auth path has its own binding checks. A quota retry descriptor would
	// incorrectly require a relay_quota_retry history row here.
	return m.relayGrant(ctx, nil)
}

func (m *Manager) relayRenewalSnapshot(ctx context.Context, target RelayBinding, job *usageJob) (record, []byte, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return record{}, nil, err
	}
	defer tx.Rollback()
	r, activation, err := m.relaySelection(tx, nil)
	if err != nil || r.ID != target.ID || activation != target.activation || r.home != job.record.home ||
		!hmac.Equal(job.record.identity, r.identity) || !m.relayActive() || !jobActive(ctx, tx, job) {
		return record{}, nil, ErrUsageDiscarded
	}
	raw, readErr := m.inspect(&r)
	if err := r.saveObservation(tx); err != nil {
		return record{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return record{}, nil, err
	}
	if readErr != nil || hmac.Equal(r.digest, target.digest) || !r.relayLoginValid(m.provider, time.Now()) {
		return record{}, nil, ErrUsageDiscarded
	}
	return r, raw, nil
}
