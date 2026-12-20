package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// ProbeRelayQuota checks an ambiguous pre-stream 429 using the exact grant
// that sent the request. A confirmed rejection can be recorded even when
// there is no eligible replacement.
func (m *Manager) ProbeRelayQuota(ctx context.Context, target RelayBinding, started time.Time, retry *time.Time) (RelayGrant, bool) {
	if !target.AllowsQuotaRetry() || !target.validRequestStart(started) {
		return RelayGrant{}, false
	}
	until, windows := m.confirmRelayQuota(ctx, target, started)
	if until.IsZero() {
		return RelayGrant{}, false
	}
	target.limitReason, target.limitResetAt = exhaustedWindow(quotaFamilies(m.provider).Primary, windows, time.Now())
	replacement, confirmed, err := m.selectRelayRetry(ctx, target, started, retry, until)
	if err != nil {
		return RelayGrant{}, confirmed
	}
	grant, err := m.relayGrant(ctx, replacement)
	if err != nil {
		return RelayGrant{}, confirmed
	}
	return grant, confirmed
}

func (m *Manager) confirmRelayQuota(ctx context.Context, target RelayBinding, started time.Time) (time.Time, []QuotaWindow) {
	adapter, ok := m.provider.(provider.Usage)
	if !ok {
		return time.Time{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	job, err := m.claimUsage(ctx, "", target.ID, func(tx *sql.Tx, r record) error {
		activation, err := m.relayActivation(tx)
		now := time.Now()
		if err != nil || !target.accepts(r, activation, started) || !m.relayQuotaAllowed(tx) ||
			!m.relayActive() || !r.relayLoginValid(m.provider, now) || r.cooling(now) || r.familyHeld(r.PrimaryFamily(), now) ||
			!r.weeklyDepletedUntil(now).IsZero() {
			return ErrUsageDiscarded
		}
		if target.egress.ProfileID != "" {
			if current, err := m.proxyRouteCurrent(ctx, tx, target.egress); err != nil || !current {
				return ErrUsageDiscarded
			}
		}
		return nil
	})
	if err != nil {
		return time.Time{}, nil
	}
	defer m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", target.ID, job.token)
	if job.raw == nil || !hmac.Equal(job.record.digest, target.digest) {
		return time.Time{}, nil
	}

	// Keep this observation local to the rejected request. Normal usage
	// checks can renew or reschedule accounts. A probe only reads quota.
	var result UsageResult
	if target.egress.Proxy != nil {
		result, err = m.routedUsage(ctx, job.raw, target.egress)
	} else {
		result, err = adapter.CheckUsage(ctx, job.raw)
	}
	if err != nil || ctx.Err() != nil || result.Health != "ready" || !jobActive(ctx, m.db, job) {
		return time.Time{}, nil
	}
	quota := adapter.SelectionQuota(result)
	if !quota.Exhausted {
		return time.Time{}, nil
	}
	now := time.Now()
	until := now.Add(20 * time.Second)
	if quota.ValidUntil != nil && quota.ValidUntil.Before(until) {
		until = *quota.ValidUntil
	}
	if !until.After(now) {
		return time.Time{}, nil
	}
	return until, result.Windows
}
