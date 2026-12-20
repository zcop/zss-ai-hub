package manager

import (
	"database/sql"
	"encoding/json"
	"time"
)

// Keep the optional detail alongside the live check in the same transaction.
// An older monitor can still write live_checks, so match the exact attempt
// before using the detail. Each profile has at most one such entry.
type limitObservation struct {
	CheckedAt time.Time   `json:"checked_at"`
	Reason    LimitReason `json:"reason"`
	ResetAt   *time.Time  `json:"reset_at,omitempty"`
}

func (l *LiveCheck) applyLimit(detail limitObservation) {
	if l.HTTPStatus != 429 || l.Health != "rate_limited" || !l.CheckedAt.Equal(detail.CheckedAt) {
		return
	}
	switch detail.Reason {
	case LimitShort, LimitWeekly:
		if detail.ResetAt != nil && !detail.ResetAt.After(l.CheckedAt) {
			return
		}
		l.LimitReason, l.LimitResetAt = detail.Reason, detail.ResetAt
	case LimitThrottled, LimitOverloaded:
		l.LimitReason = detail.Reason
	}
}

func (r record) saveLimit(tx *sql.Tx, live *LiveCheck, result UsageResult) error {
	live.applyLimit(limitObservation{live.CheckedAt, result.LimitReason, result.LimitResetAt})
	key := r.Provider + ".limit." + r.ID
	if live.LimitReason == "" {
		if r.Live == nil || r.Live.HTTPStatus != 429 {
			return nil
		}
		_, err := tx.Exec("DELETE FROM settings WHERE key=?", key)
		return err
	}
	raw, err := json.Marshal(limitObservation{live.CheckedAt, live.LimitReason, live.LimitResetAt})
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, string(raw))
	return err
}
