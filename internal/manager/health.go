package manager

import "time"

type LiveCheck struct {
	ConsecutiveFailures int         `json:"consecutive_failures,omitempty"`
	Health              string      `json:"health"`
	HTTPStatus          int         `json:"http_status,omitempty"`
	CheckedAt           time.Time   `json:"checked_at"`
	NextCheckAt         time.Time   `json:"next_check_at"`
	RetryAt             *time.Time  `json:"retry_at,omitempty"`
	LimitReason         LimitReason `json:"limit_reason,omitempty"`
	LimitResetAt        *time.Time  `json:"limit_reset_at,omitempty"`
}

func (p Profile) role() string {
	switch {
	case p.RemovedAt != nil:
		return "removed"
	case !p.Enabled:
		return "disabled"
	case p.Active:
		return "active"
	default:
		return "standby"
	}
}

func (p Profile) health(now time.Time) string {
	switch {
	case p.cooling(now):
		return "cooldown"
	case p.Status != "saved":
		return "local_error"
	case p.hasCurrentWeeklyDepletion(now):
		return "depleted"
	case p.Live != nil && p.Live.Health != "ready":
		return p.Live.Health
	case p.ExpiresAt != nil && !p.ExpiresAt.After(now):
		return "refresh_needed"
	case p.Live == nil || p.Quota == nil:
		return "pending"
	case !p.freshQuota(now) || p.Quota.Selection.ValidUntil != nil && !p.Quota.Selection.ValidUntil.After(now):
		return "stale"
	case p.Quota.Selection.Exhausted:
		return "depleted"
	case p.Quota.Selection.Incomplete:
		// A successful provider check can still prove the account is usable
		// for a direct request. Some providers omit a reset timestamp until
		// that window has been used, so treating
		// the whole profile as unsupported makes a valid login look broken.
		// Selection still requires complete quota evidence below.
		return "ready"
	default:
		return "ready"
	}
}

// Every route needs a quota snapshot from the same live check. A clock
// rollback can make even a matching pair of observations untrustworthy.
func (p Profile) freshQuota(now time.Time) bool {
	return p.Live != nil && p.Quota != nil && !p.Quota.ObservedAt.IsZero() &&
		!p.Quota.ObservedAt.After(now) && p.Live.CheckedAt.Equal(p.Quota.ObservedAt) &&
		p.Live.NextCheckAt.After(now)
}

func (p Profile) hasCurrentWeeklyDepletion(now time.Time) bool {
	return p.Live != nil && p.Quota != nil &&
		(p.Live.Health == "ready" || p.Live.Health == "stale") && p.Live.CheckedAt.Equal(p.Quota.ObservedAt) &&
		(p.ExpiresAt == nil || p.ExpiresAt.After(now)) && !p.weeklyDepletedUntil(now).IsZero()
}
