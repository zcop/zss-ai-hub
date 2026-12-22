package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrCandidateChanged = errors.New("the next profile changed, review the current selection and retry")

func (m *Manager) SwitchNext(ctx context.Context) (Profile, error) {
	return m.SwitchStandby(ctx, "", SwitchOptions{})
}

// SwitchExpected runs the normal standby selection under the activation
// transaction, but only switches if the displayed candidate still wins.
func (m *Manager) SwitchExpected(ctx context.Context, expectedID string) (Profile, error) {
	if expectedID == "" {
		return Profile{}, ErrCandidateChanged
	}
	return m.SwitchStandby(ctx, expectedID, SwitchOptions{})
}

// SwitchStandby optionally requires the displayed candidate to still win.
func (m *Manager) SwitchStandby(ctx context.Context, expectedID string, options SwitchOptions) (Profile, error) {
	return m.SwitchStandbyForFamily(ctx, quotaFamilies(m.provider).Primary, expectedID, options)
}

// SwitchStandbyForFamily explicitly selects a replacement using the requested
// quota family, regardless of the automatic switch mode.
func (m *Manager) SwitchStandbyForFamily(ctx context.Context, family, expectedID string, options SwitchOptions) (Profile, error) {
	var route *familyRoute
	if family != quotaFamilies(m.provider).Primary {
		adapter, err := m.familyAdapter(family)
		if err != nil {
			return Profile{}, err
		}
		route = &familyRoute{adapter: adapter, family: family}
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	policy, err := m.readPolicy(tx)
	if err != nil {
		return Profile{}, err
	}
	current, err := m.active(tx)
	if err != nil && !errors.Is(err, errNoActive) {
		return Profile{}, err
	}
	opts := activationOptions{requireReady: true, restartDaemon: options.RestartDaemon}
	reason := "next"
	var next record
	requireProxy, err := m.standbyNeedsProxy(ctx, tx, current.ID, policy)
	if err != nil {
		return Profile{}, err
	}
	if route == nil {
		next, err = m.chooseStandby(ctx, tx, current.Name, policy, expectedID, requireProxy)
	} else {
		if m.relayRunning != nil {
			route.relay, err = m.relayRunning(m.root)
			if err != nil {
				return Profile{}, errors.New("cannot verify relay status for family selection")
			}
		}
		route.policy = policy
		opts.route, opts.relayOnly, opts.explicitNext = route, route.relay, true
		reason += "_" + family
		next, err = m.chooseFamilyStandby(ctx, tx, current.Name, expectedID, *route, requireProxy)
	}
	if err != nil {
		return Profile{}, err
	}
	if next.ID == "" {
		if expectedID != "" {
			// Keep any invalidated file observation for the next dashboard read.
			return Profile{}, errors.Join(ErrCandidateChanged, tx.Commit())
		}
		return Profile{}, errors.Join(errors.New("no eligible standby with fresh quota, run zai usage "+m.provider.ID()), tx.Commit())
	}
	if err := m.activate(ctx, tx, &next, reason, opts); err != nil {
		return Profile{}, err
	}
	next.Active = true
	return next.display(), nil
}

func (m *Manager) switchReason(r record, policy SwitchPolicy, now time.Time, relay bool) string {
	// A confirmed rejection can outlive the request that received it.
	// A later check can supply a ready standby for the next user turn.
	if relay && !policy.QuotaPaused && r.relayQuotaBlocked(now) &&
		r.Enabled && !r.cooling(now) && r.relayLoginValid(m.provider, now) {
		return "quota"
	}
	// A failed observation is retained until the next check succeeds. Its
	// deadline still limits how long that failure can authorize a switch,
	// including when a different profile has just been refreshed. A
	// confirmed weekly depletion remains valid through its own reset.
	if r.Live != nil && (r.Live.CheckedAt.After(now) ||
		!r.Live.NextCheckAt.After(now) && !r.hasCurrentWeeklyDepletion(now)) {
		return ""
	}
	switch r.health(now) {
	case "depleted":
		if !policy.QuotaPaused {
			return "quota"
		}
	case "ready":
		if policy.QuotaPaused {
			return ""
		}
		if policy.Pools != "" {
			if policy.pools(r.Quota, now).blocked {
				return "pool_quota"
			}
		} else if r.lowBalance(policy) {
			return "quota"
		}
	case "auth_required", "refresh_failed":
		if policy.InvalidAuth {
			return "auth_required"
		}
	case "local_error":
		// Do not replace an invalid, unrecognized or unreadable file.
		if policy.InvalidAuth && r.Status == "missing" {
			return "auth_required"
		}
	case "unavailable", "network_error", "rate_limited", "forbidden", "invalid_response", "route_error", "error":
		if r.Relay != nil && r.Relay.Health == "ok" && r.Relay.CheckedAt.After(r.Live.CheckedAt) {
			return ""
		}
		if policy.FailureThreshold > 0 && r.Live != nil && r.Live.ConsecutiveFailures >= policy.FailureThreshold {
			return "refresh_failures"
		}
	}
	return ""
}

func (r record) lowBalance(policy SwitchPolicy) bool {
	value := r.Quota.Selection.Remaining
	return value != nil && *value <= policy.Threshold
}

func (m *Manager) chooseStandby(ctx context.Context, tx *sql.Tx, current string, policy SwitchPolicy, expectedID string, requireProxy bool) (record, error) {
	candidates, err := m.records(tx, false)
	if err != nil {
		return record{}, err
	}
	return m.chooseStandbyFrom(ctx, tx, candidates, current, policy, expectedID, requireProxy)
}

func (m *Manager) chooseStandbyFrom(ctx context.Context, tx *sql.Tx, candidates []record, current string, policy SwitchPolicy, expectedID string, requireProxy bool) (record, error) {
	return m.chooseVerifiedStandby(ctx, tx, candidates, current, policy.Strategy, expectedID, requireProxy, func(r record, now time.Time) (SelectionQuota, bool) {
		if !r.eligibleForSelection(policy, now) {
			return SelectionQuota{}, false
		}
		return r.Quota.Selection, true
	})
}

func (m *Manager) chooseFamilyStandby(ctx context.Context, tx *sql.Tx, current, expectedID string, route familyRoute, requireProxy bool) (record, error) {
	candidates, err := m.records(tx, false)
	if err != nil {
		return record{}, err
	}
	return m.chooseVerifiedStandby(ctx, tx, candidates, current, route.policy.Strategy, expectedID, requireProxy, route.eligible)
}

func (m *Manager) chooseVerifiedStandby(ctx context.Context, tx *sql.Tx, candidates []record, current, strategy, expectedID string,
	requireProxy bool, quota func(record, time.Time) (SelectionQuota, bool)) (record, error) {
	relay := m.relayActive()
	for {
		now := time.Now()
		best := rankStandby(candidates, current, strategy, func(r record) (SelectionQuota, bool) {
			if r.Active || r.Name == current {
				return SelectionQuota{}, false
			}
			return quota(r, now)
		})
		if best < 0 {
			return record{}, nil
		}
		r := candidates[best]
		usable, err := m.proxyStandbyEligible(ctx, tx, r.ID, relay, requireProxy)
		if err != nil {
			return record{}, err
		}
		if !usable {
			candidates[best].Enabled = false
			continue
		}
		if expectedID != "" && r.ID != expectedID {
			return record{}, nil
		}
		// Recheck the selected file before publishing. A changed file
		// invalidates its old quota, even for a legitimate rotation.
		m.observe(&r)
		if err := r.saveObservation(tx); err != nil {
			return record{}, err
		}
		if _, eligible := quota(r, time.Now()); !eligible {
			candidates[best].Enabled = false // skip for this decision only
			continue
		}
		return r, nil
	}
}

func (r record) eligibleStandby(current string, policy SwitchPolicy, now time.Time) bool {
	return !r.Active && r.Name != current && r.eligibleForSelection(policy, now)
}

func (r record) eligibleForSelection(policy SwitchPolicy, now time.Time) bool {
	if !r.Enabled || r.busy(now) || r.health(now) != "ready" || r.familyHeld(r.PrimaryFamily(), now) {
		return false
	}
	if !policy.QuotaPaused && policy.Pools != "" {
		return policy.pools(r.Quota, now).usable
	}
	return !r.lowBalance(policy)
}

// Profiles are in name order, providing deterministic ties. Unknown short
// windows can be used after known balances, never as a made-up percentage.
func bestStandby(records []record, current string, policy SwitchPolicy, now time.Time) int {
	return rankStandby(records, current, policy.Strategy, func(r record) (SelectionQuota, bool) {
		if !r.eligibleStandby(current, policy, now) {
			return SelectionQuota{}, false
		}
		return r.Quota.Selection, true
	})
}

func rankStandby(records []record, current, strategy string, quota func(record) (SelectionQuota, bool)) int {
	best := -1
	var bestQuota SelectionQuota
	type candidate struct {
		index int
		quota SelectionQuota
	}
	var ranked []candidate
	for i, r := range records {
		q, eligible := quota(r)
		if !eligible {
			continue
		}
		if strategy == "round-robin" {
			if r.Name > current {
				return i
			}
			if best < 0 {
				best = i
			}
			continue
		}
		score := q.Remaining
		if best < 0 || (score != nil && (bestQuota.Remaining == nil || *score > *bestQuota.Remaining)) {
			best, bestQuota = i, q
		}
		if strategy == "smart" && score != nil {
			ranked = append(ranked, candidate{i, q})
		}
	}
	if len(ranked) == 0 {
		return best
	}
	// Prefer an earlier reset among balances within ten percentage points
	// of the highest. A higher balance wins ties, then the profile name.
	cutoff := *bestQuota.Remaining - 10
	for _, candidate := range ranked {
		i, q, b := candidate.index, candidate.quota, bestQuota
		if *q.Remaining < cutoff || q.ResetAt == nil {
			continue
		}
		if b.ResetAt == nil || q.ResetAt.Before(*b.ResetAt) || (q.ResetAt.Equal(*b.ResetAt) &&
			(*q.Remaining > *b.Remaining || (*q.Remaining == *b.Remaining && i < best))) {
			best, bestQuota = i, q
		}
	}
	return best
}
