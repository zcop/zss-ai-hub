package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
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
	return m.switchStandby(ctx, "", expectedID, options)
}

// SwitchStandbyForFamily explicitly selects a replacement using the requested
// quota family, regardless of the automatic switch mode.
func (m *Manager) SwitchStandbyForFamily(ctx context.Context, family, expectedID string, options SwitchOptions) (Profile, error) {
	if family == "" {
		return Profile{}, errors.New("specify a quota family")
	}
	return m.switchStandby(ctx, family, expectedID, options)
}

func (m *Manager) switchStandby(ctx context.Context, family, expectedID string, options SwitchOptions) (Profile, error) {
	var route *familyRoute
	_, worker := m.provider.(provider.Worker)
	if family != "" && (worker || family != quotaFamilies(m.provider).Primary) {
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
	if r.poolFamilies != nil && !policy.QuotaPaused && !r.workerAccessDenied() {
		if reason := r.workerQuotaReason(policy, now); reason != "" {
			return reason
		}
	}
	// A failed observation is retained until the next check succeeds. Its
	// deadline still limits how long that failure can authorize a switch,
	// including when a different profile has just been refreshed. A
	// confirmed weekly depletion remains valid through its own reset.
	if r.Live != nil && (r.Live.CheckedAt.After(now) ||
		!r.Live.NextCheckAt.After(now) && !r.hasCurrentWeeklyDepletion(now)) {
		return ""
	}
	health := r.health(now)
	// Only the worker policy above may turn a native balance into a
	// quota switch, including a selected family displayed as depleted.
	if r.poolFamilies != nil && (health == "ready" || health == "depleted") {
		return ""
	}
	switch health {
	case "depleted":
		if !policy.QuotaPaused {
			return "quota"
		}
	case "ready":
		if policy.QuotaPaused {
			return ""
		}
		if policy.Pools != "" {
			if r.evaluatePools(policy, now).blocked {
				return "pool_quota"
			}
		} else if r.lowBalance(policy) {
			return "quota"
		}
	case "auth_required", "refresh_failed":
		if policy.InvalidAuth {
			return "auth_required"
		}
	case "verification_required":
		if policy.InvalidAuth {
			return "verification_required"
		}
	case "local_error":
		// Do not replace an invalid, unrecognized or unreadable file.
		if policy.InvalidAuth && r.Status == "missing" {
			return "auth_required"
		}
	case "unavailable", "rate_limited", "forbidden", "invalid_response", "route_error", "error":
		if r.Relay != nil && r.Relay.Health == "ok" && r.Relay.CheckedAt.After(r.Live.CheckedAt) {
			return ""
		}
		if policy.FailureThreshold > 0 && r.Live != nil && r.Live.ConsecutiveFailures >= policy.FailureThreshold {
			return "refresh_failures"
		}
	}
	return ""
}

func (r record) familyThreshold(policy SwitchPolicy) float64 {
	if r.poolFamilies != nil && !policy.QuotaPaused && policy.includesPool(r.PrimaryFamily()) {
		return policy.PoolThreshold
	}
	if r.workerAlternate {
		return policy.AlternateThreshold
	}
	return policy.Threshold
}

func (r record) lowBalance(policy SwitchPolicy) bool {
	value := r.Quota.Selection.Remaining
	return value != nil && *value <= r.familyThreshold(policy)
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
		return r.standbyBalance(policy), true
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
	// A partial provider response may prove that the login works while still
	// omitting a limiting window or its reset. Keep the account visible and
	// usable for an explicit request, but do not make it an automatic standby
	// until all selection windows are known.
	if r.Quota == nil || r.Quota.Selection.Incomplete {
		return false
	}
	if !policy.QuotaPaused && policy.Pools != "" {
		// Like an explicit family route, a worker standby must be able
		// to serve the requested model even if a different pool is full.
		if r.poolFamilies != nil && r.lowBalance(policy) {
			return false
		}
		return r.evaluatePools(policy, now).usable
	}
	return !r.lowBalance(policy)
}

// Profiles are in name order. Flat follows that list. Smart uses measured
// weekly balances first and never turns an unknown weekly value into 100%.
func bestStandby(records []record, current string, policy SwitchPolicy, now time.Time) int {
	return rankStandby(records, current, policy.Strategy, func(r record) (SelectionQuota, bool) {
		if !r.eligibleStandby(current, policy, now) {
			return SelectionQuota{}, false
		}
		return r.standbyBalance(policy), true
	})
}

func rankStandby(records []record, current, strategy string, quota func(record) (SelectionQuota, bool)) int {
	// Finish ranking marked profiles first. Flat must wrap within that
	// group, and Smart must only compare balances within the same group.
	for _, priority := range []bool{true, false} {
		if best := rankStandbyGroup(records, current, strategy, priority, quota); best >= 0 {
			return best
		}
	}
	return -1
}

func rankStandbyGroup(records []record, current, strategy string, priority bool, quota func(record) (SelectionQuota, bool)) int {
	flat := strategy == "flat" || strategy == "round-robin"
	wrap := -1
	var candidates []standbyCandidate
	weeklyKnown := false
	for i := range records {
		if records[i].Priority != priority {
			continue
		}
		r := records[i]
		q, eligible := quota(r)
		if !eligible {
			continue
		}
		if flat {
			if r.Name > current {
				return i
			}
			if wrap < 0 {
				wrap = i
			}
			continue
		}
		if candidates == nil {
			candidates = make([]standbyCandidate, 0, len(records))
		}
		// Only the requested family can supply ranking evidence. Some
		// providers use the minimum of both windows for eligibility.
		if q.ShortRemaining != nil {
			q.Remaining = q.ShortRemaining
		}
		weeklyKnown = weeklyKnown || q.WeeklyRemaining != nil
		candidates = append(candidates, standbyCandidate{i, q})
	}
	if len(candidates) == 0 {
		return wrap
	}
	if weeklyKnown {
		best := -1
		for i, c := range candidates {
			if c.quota.WeeklyRemaining == nil {
				continue
			}
			if best < 0 || smartWeeklyBetter(c, candidates[best]) {
				best = i
			}
		}
		if best >= 0 {
			return candidates[best].index
		}
	}
	return rankSmartShort(candidates)
}

type standbyCandidate struct {
	index int
	quota SelectionQuota
}

func smartWeeklyBetter(a, b standbyCandidate) bool {
	candidate, current := a.quota, b.quota
	if current.WeeklyRemaining == nil || *candidate.WeeklyRemaining > *current.WeeklyRemaining {
		return true
	}
	if *candidate.WeeklyRemaining < *current.WeeklyRemaining {
		return false
	}
	if candidate.Remaining != nil && (current.Remaining == nil || *candidate.Remaining > *current.Remaining) {
		return true
	}
	if candidate.Remaining == nil || current.Remaining == nil || *candidate.Remaining != *current.Remaining {
		return false
	}
	if candidate.WeeklyResetAt != nil || current.WeeklyResetAt != nil {
		if candidate.WeeklyResetAt == nil {
			return false
		}
		if current.WeeklyResetAt == nil || candidate.WeeklyResetAt.Before(*current.WeeklyResetAt) {
			return true
		}
		if !candidate.WeeklyResetAt.Equal(*current.WeeklyResetAt) {
			return false
		}
	}
	return a.index < b.index
}

func rankSmartShort(candidates []standbyCandidate) int {
	best := -1
	for i, c := range candidates {
		if c.quota.Remaining != nil && (best < 0 || candidates[best].quota.Remaining == nil || *c.quota.Remaining > *candidates[best].quota.Remaining) {
			best = i
		}
	}
	if best < 0 {
		return candidates[0].index
	}
	cutoff := *candidates[best].quota.Remaining - 10
	for i, c := range candidates {
		if c.quota.Remaining == nil || *c.quota.Remaining < cutoff || c.quota.ResetAt == nil {
			continue
		}
		b := candidates[best]
		if b.quota.ResetAt == nil || c.quota.ResetAt.Before(*b.quota.ResetAt) ||
			(c.quota.ResetAt.Equal(*b.quota.ResetAt) && (*c.quota.Remaining > *b.quota.Remaining ||
				(*c.quota.Remaining == *b.quota.Remaining && i < best))) {
			best = i
		}
	}
	return candidates[best].index
}
