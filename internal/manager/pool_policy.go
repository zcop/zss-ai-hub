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

func (p SwitchPolicy) pools(q *Quota, now time.Time) poolDecision {
	if !p.poolSnapshotFresh(q, now) {
		return poolDecision{}
	}
	all := p.Match == "all"
	decision := poolDecision{blocked: all, usable: !all}
	for name := range strings.SplitSeq(p.Pools, ",") {
		status := p.pool(q.Windows, name, now)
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

func (p SwitchPolicy) poolSnapshotFresh(q *Quota, now time.Time) bool {
	return q != nil && !q.ObservedAt.IsZero() && !q.ObservedAt.After(now) &&
		now.Sub(q.ObservedAt) <= time.Duration(p.MaxAgeSeconds)*time.Second
}

func (p SwitchPolicy) pool(windows []QuotaWindow, name string, now time.Time) poolDecision {
	seen, unknown := false, false
	for _, w := range windows {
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
		if w.Window == "weekly" {
			threshold = 0
		}
		if *v <= threshold {
			return poolDecision{blocked: true}
		}
	}
	return poolDecision{usable: seen && !unknown}
}
