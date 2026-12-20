package manager

import "time"

// CurrentLimit resolves the last rejection against subsequent observations.
// An early usage check can update the quota while a relay retry delay remains.
func (p Profile) CurrentLimit(now time.Time) LimitReason {
	live := p.Live
	if live == nil || live.HTTPStatus != 429 || live.Health != "rate_limited" ||
		live.CheckedAt.After(now) || p.Relay != nil && p.Relay.CheckedAt.After(live.CheckedAt) {
		return ""
	}
	switch live.LimitReason {
	case LimitThrottled, LimitOverloaded:
		return live.LimitReason
	case LimitShort, LimitWeekly, "":
		if p.Quota != nil && p.Quota.ObservedAt.After(live.CheckedAt) && !p.Quota.ObservedAt.After(now) {
			reason, _ := exhaustedWindow(p.PrimaryFamily(), p.Quota.Windows, now)
			return reason
		}
		if live.LimitResetAt != nil {
			if !live.LimitResetAt.After(now) {
				return ""
			}
		} else if !live.NextCheckAt.After(now) {
			return ""
		}
		return live.LimitReason
	default:
		return ""
	}
}

// Only an empty ordinary window explains a quota denial. A different pool,
// a low balance or a provider-wide denial cannot identify the window.
func exhaustedWindow(family string, windows []QuotaWindow, now time.Time) (LimitReason, *time.Time) {
	var reason LimitReason
	var reset *time.Time
	for _, w := range windows {
		if w.Pool != family || w.RemainingPercent == nil || *w.RemainingPercent != 0 ||
			w.ResetAt != nil && !w.ResetAt.After(now) {
			continue
		}
		switch w.Window {
		case "weekly":
			return LimitWeekly, w.ResetAt
		case "short":
			reason, reset = LimitShort, w.ResetAt
		}
	}
	return reason, reset
}
