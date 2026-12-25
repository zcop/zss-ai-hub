package manager

import (
	"math"
	"strings"
	"time"
)

// A missing or expired reading can neither trigger a switch nor prove that
// a replacement is usable. A pool may have several windows of its own.
type poolDecision struct {
	blocked, usable bool
}

func (r record) evaluatePools(p SwitchPolicy, now time.Time) poolDecision {
	if !p.poolSnapshotFresh(r.Quota, now) {
		return poolDecision{}
	}
	all := p.Match == "all"
	decision := poolDecision{blocked: all, usable: !all}
	for name := range strings.SplitSeq(p.Pools, ",") {
		status := r.evaluatePool(p, name, now)
		if all {
			decision.blocked = decision.blocked && status.blocked
			decision.usable = decision.usable || status.usable
		} else {
			decision.blocked = decision.blocked || status.blocked
			decision.usable = decision.usable && status.usable
		}
	}
	return decision
}

func (r record) evaluatePool(p SwitchPolicy, name string, now time.Time) poolDecision {
	if r.poolFamilies != nil {
		families := r.poolFamilies.Families()
		if name == families.Primary || name == families.Alternate {
			if r.familyHeld(name, now) {
				return poolDecision{}
			}
			q, known := r.poolFamilies.FamilyQuota(r.Quota, name)
			if q.ValidUntil != nil && !q.ValidUntil.After(now) {
				return poolDecision{}
			}
			if q.Exhausted {
				return poolDecision{blocked: true}
			}
			if !known || q.Remaining == nil {
				return poolDecision{}
			}
			return poolDecision{blocked: *q.Remaining <= p.PoolThreshold, usable: *q.Remaining > p.PoolThreshold}
		}
	}
	seen, unknown := false, false
	for _, w := range r.Quota.Windows {
		if w.Pool != name {
			continue
		}
		seen = true
		v := w.RemainingPercent
		if w.ResetAt == nil || !w.ResetAt.After(now) || v == nil || math.IsNaN(*v) || *v < 0 || *v > 100 {
			unknown = true
			continue
		}
		threshold := p.PoolThreshold
		if w.Window == "weekly" && r.poolFamilies == nil {
			threshold = 0
		}
		if *v <= threshold {
			return poolDecision{blocked: true}
		}
	}
	return poolDecision{usable: seen && !unknown}
}

func (p SwitchPolicy) poolSnapshotFresh(q *Quota, now time.Time) bool {
	return q != nil && !q.ObservedAt.IsZero() && !q.ObservedAt.After(now) &&
		now.Sub(q.ObservedAt) <= time.Duration(p.MaxAgeSeconds)*time.Second
}

// When both families must be ready, Smart compares the smaller weekly
// balance and uses the smaller short balance to break ties. Keep each
// provider snapshot intact for the dashboard and explicit family routes.
func (r record) standbyBalance(p SwitchPolicy) SelectionQuota {
	q := r.Quota.Selection
	if r.poolFamilies == nil || p.QuotaPaused || p.Match != "any" {
		return q
	}
	f := r.poolFamilies.Families()
	if !p.includesPool(f.Primary) || !p.includesPool(f.Alternate) {
		return q
	}
	other := f.Alternate
	if r.workerAlternate {
		other = f.Primary
	}
	b, known := r.poolFamilies.FamilyQuota(r.Quota, other)
	if !known {
		return q
	}
	if b.WeeklyRemaining != nil && (q.WeeklyRemaining == nil || *b.WeeklyRemaining < *q.WeeklyRemaining) {
		q.WeeklyRemaining, q.WeeklyResetAt = b.WeeklyRemaining, b.WeeklyResetAt
	}
	if b.ShortRemaining != nil && (q.ShortRemaining == nil || *b.ShortRemaining < *q.ShortRemaining) {
		q.ShortRemaining = b.ShortRemaining
	}
	return q
}
