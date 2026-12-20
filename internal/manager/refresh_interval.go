package manager

import (
	"context"
	"errors"
	"time"
)

const DefaultRefreshInterval = 30 * time.Minute

// Keep the interval on the profile. Credentials, leases and live observations
// can all be replaced without resetting the user's scheduling preference.
// The upper limit is the largest whole number of seconds in time.Duration.
const schemaV8 = `
ALTER TABLE profiles ADD COLUMN refresh_interval_seconds INTEGER NOT NULL DEFAULT 1800
 CHECK (refresh_interval_seconds BETWEEN 60 AND 9223372036);
`

var errRefreshInterval = errors.New("use a whole-second interval of at least 1m, such as 5m or 1h, or default")

func (p Profile) RefreshInterval() time.Duration {
	if p.RefreshIntervalSeconds == 0 {
		return DefaultRefreshInterval
	}
	return time.Duration(p.RefreshIntervalSeconds) * time.Second
}

func ParseRefreshInterval(value string) (time.Duration, error) {
	if value == "default" {
		return DefaultRefreshInterval, nil
	}
	interval, err := time.ParseDuration(value)
	if err != nil || interval < time.Minute || interval%time.Second != 0 {
		return 0, errRefreshInterval
	}
	return interval, nil
}

func (m *Manager) SetRefreshInterval(ctx context.Context, name string, interval time.Duration) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.setRefreshInterval(ctx, m.lookup, name, interval)
}

func (m *Manager) SetRefreshIntervalByID(ctx context.Context, id string, interval time.Duration) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	return m.setRefreshInterval(ctx, m.lookupID, id, interval)
}

// Shorten a healthy deadline immediately. Never make a stale reading fresh
// again, postpone a log-watch check or shorten a failure retry by editing
// the schedule. A longer interval applies to the next successful check.
func (m *Manager) setRefreshInterval(ctx context.Context, lookup profileLookup, target string, interval time.Duration) (Profile, error) {
	if interval < time.Minute || interval%time.Second != 0 {
		return Profile{}, errRefreshInterval
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	r, err := lookup(tx, target)
	if err != nil {
		return Profile{}, err
	}
	r.RefreshIntervalSeconds = int64(interval / time.Second)
	if _, err := tx.ExecContext(ctx, "UPDATE profiles SET refresh_interval_seconds=? WHERE id=?", r.RefreshIntervalSeconds, r.ID); err != nil {
		return Profile{}, err
	}
	if live := r.Live; live != nil && live.Health == "ready" {
		next := live.CheckedAt.Add(interval)
		if live.RetryAt != nil && live.RetryAt.After(next) {
			next = *live.RetryAt
		}
		if next.Before(live.NextCheckAt) {
			live.NextCheckAt = next.UTC()
			if _, err := tx.ExecContext(ctx, "UPDATE live_checks SET next_check_at=? WHERE profile_id=?", live.NextCheckAt, r.ID); err != nil {
				return Profile{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	return r.display(), nil
}
