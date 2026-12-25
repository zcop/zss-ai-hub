package manager

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type CachedUsageReport struct {
	Account        Profile         `json:"account"`
	PoolEvaluation *PoolEvaluation `json:"pool_evaluation,omitempty"`
	ExternalUsage  *ExternalUsage  `json:"external_usage,omitempty"`
}

// PoolEvaluation describes the named pool rules alone. Overall readiness
// also depends on credentials, holds and other account state.
type PoolEvaluation struct {
	Pools             string  `json:"pools"`
	Match             string  `json:"match"`
	Threshold         float64 `json:"threshold_percent"`
	MaxAgeSeconds     int     `json:"max_age_seconds"`
	Fresh             bool    `json:"fresh"`
	Triggered         bool    `json:"triggered"`
	ReplacementUsable bool    `json:"replacement_usable"`
}

// CachedUsage reads the last usage observation and policy in one catalog
// snapshot. An empty target selects the active profile. A target starting
// with @ selects the stable profile ID.
func (m *Manager) CachedUsage(ctx context.Context, target string) (CachedUsageReport, error) {
	var report CachedUsageReport
	id, byID := strings.CutPrefix(target, "@")
	if byID && id == "" {
		return report, ErrProfileUnavailable
	}
	if target != "" && !byID && !profileName.MatchString(target) {
		return report, errProfileName
	}
	if m.db == nil {
		if target == "" {
			return report, errNoActive
		}
		return report, ErrProfileUnavailable
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return report, err
	}
	if version < 9 {
		return report, errors.New("cached usage requires catalog migration, run zai accounts first")
	}

	var r record
	switch {
	case byID:
		r, err = m.lookupID(tx, id)
	case target == "":
		r, err = m.active(tx)
	default:
		r, err = m.lookup(tx, target)
	}
	if err != nil {
		return report, err
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return report, err
	}
	now := time.Now()
	report.Account = r.displayAt(now)
	if !policy.QuotaPaused && policy.Pools != "" {
		report.PoolEvaluation = policy.evaluateCachedPools(r, now)
	}
	if version >= 10 {
		report.ExternalUsage, err = readExternalUsage(ctx, tx, r.ID)
		if err != nil {
			return report, err
		}
	}
	return report, ctx.Err()
}

func (p SwitchPolicy) evaluateCachedPools(profile record, now time.Time) *PoolEvaluation {
	evaluation := &PoolEvaluation{
		Pools: p.Pools, Match: p.Match, Threshold: p.PoolThreshold, MaxAgeSeconds: p.MaxAgeSeconds,
	}
	live, quota := profile.Live, profile.Quota
	if profile.Status != "saved" || profile.ExpiresAt != nil && !profile.ExpiresAt.After(now) ||
		live == nil || live.Health != "ready" || live.HTTPStatus >= 300 || !live.NextCheckAt.After(now) ||
		!p.poolSnapshotFresh(quota, now) || !live.CheckedAt.Equal(quota.ObservedAt) {
		return evaluation
	}
	decision := profile.evaluatePools(p, now)
	evaluation.Fresh, evaluation.Triggered, evaluation.ReplacementUsable = true, decision.blocked, decision.usable
	if profile.poolFamilies != nil && p.PoolThreshold == 0 {
		evaluation.Triggered = evaluation.Triggered && profile.confirmedWorkerQuota(p, now)
	}
	return evaluation
}
