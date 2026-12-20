package manager

import (
	"context"
	"strings"
	"time"
)

// ClearBad resets manager holds and the failed-check counter. It retains
// the last provider observation and any provider retry deadline.
func (m *Manager) ClearBad(ctx context.Context, target string) (Profile, error) {
	lookup := m.lookup
	if id, byID := strings.CutPrefix(target, "@"); byID {
		target, lookup = id, m.lookupID
	} else if !profileName.MatchString(target) {
		return Profile{}, errProfileName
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
	if r.busy(time.Now()) {
		return Profile{}, ErrProfileBusy
	}
	for _, query := range []string{
		"UPDATE profiles SET cooldown_until=NULL WHERE id=?",
		"DELETE FROM family_holds WHERE profile_id=?",
		"UPDATE live_checks SET consecutive_failures=0 WHERE profile_id=?",
	} {
		if _, err := tx.ExecContext(ctx, query, r.ID); err != nil {
			return Profile{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	r.CooldownUntil, r.FamilyHolds = nil, nil
	if r.Live != nil {
		r.Live.ConsecutiveFailures = 0
	}
	return r.display(), nil
}
