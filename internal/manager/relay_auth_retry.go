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
	defer m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", target.ID, job.token)
	if job.raw == nil {
		return RelayGrant{}, ErrInvalidCredentials
	}
	if hmac.Equal(job.record.digest, target.digest) && m.jobActive(ctx, job) && m.unchanged(job.record, job.raw) == nil {
		// A provider can commit a valid rotation and then lose the response.
		// Recheck the file before deciding whether renewal succeeded.
		_ = refresher.RefreshSession(ctx, job.record.home, job.raw)
	}
	r, raw, err := m.relayRenewalSnapshot(ctx, target, job)
	if err != nil {
		return RelayGrant{}, err
	}
	binding := RelayBinding{ID: r.ID, activation: target.activation, digest: r.digest}
	grant, err := m.routeRelayGrant(ctx, adapter, r, raw, binding, nil)
	if err != nil {
		return RelayGrant{}, err
	}
	if grant.WorkspaceID != rejected.WorkspaceID || grant.AccessToken == "" || grant.AccessToken == rejected.AccessToken {
		// A metadata-only change cannot make a rejected OAuth token valid.
		_ = m.recordRelay(ctx, binding, failure, time.Now().UTC())
		return RelayGrant{}, ErrUsageDiscarded
	}
	return grant, nil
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
