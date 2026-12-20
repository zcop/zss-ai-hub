package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// A report can arrive as late as a relay request's time limit.
const failureBindingLifetime = 30 * time.Minute

type FailureBinding struct {
	Token     string `json:"token"`
	Profile   string `json:"profile"`
	ProfileID string `json:"profile_id"`
	Relay     bool   `json:"relay"`
}

// BindFailure gives an external client an opaque reference to the current
// activation and credential file before it runs a request.
func (m *Manager) BindFailure(ctx context.Context) (FailureBinding, error) {
	if m.db == nil {
		return FailureBinding{}, errNoActive
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return FailureBinding{}, err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return FailureBinding{}, err
	}
	if version < 9 {
		return FailureBinding{}, errors.New("failure reports require catalog migration, run zai accounts first")
	}
	r, activation, relay, err := m.failureSelection(tx)
	if err != nil {
		return FailureBinding{}, err
	}
	now := time.Now().UTC()
	token := m.failureBinding(r, activation, relay, now.UnixNano())
	return FailureBinding{Token: base64.RawURLEncoding.EncodeToString(token), Profile: r.Name, ProfileID: r.ID, Relay: relay}, ctx.Err()
}

func (m *Manager) failureSelection(tx *sql.Tx) (record, int64, bool, error) {
	if err := m.checkPendingSwitch(); err != nil {
		return record{}, 0, false, err
	}
	r, err := m.active(tx)
	if err != nil {
		return record{}, 0, false, err
	}
	var relay bool
	if m.relayRunning != nil {
		relay, err = m.relayRunning(m.root)
		if err != nil {
			return record{}, 0, false, errors.New("cannot verify relay status for failure reporting")
		}
	}
	if !relay {
		if r.storage == nil {
			return record{}, 0, false, errors.New("activate a profile before reporting a failure")
		}
		home, err := m.resolveWorkingHome(tx, false)
		if err != nil {
			return record{}, 0, false, err
		}
		if home != r.home {
			return record{}, 0, false, ErrUsageDiscarded
		}
	}
	if err := m.observe(&r); err != nil {
		return record{}, 0, false, err
	}
	activation, err := m.relayActivation(tx)
	return r, activation, relay, err
}

func (m *Manager) failureBinding(r record, activation int64, relay bool, issued int64) []byte {
	// The outside client receives only the issue time and a domain-specific
	// MAC. The catalog fingerprint itself never leaves the manager.
	out := binary.BigEndian.AppendUint64(nil, uint64(issued))
	message := fmt.Appendf(nil, "failure-report\x00%s\x00%s\x00%d\x00%t\x00%d\x00", r.Provider, r.ID, activation, relay, issued)
	return append(out, m.digest(append(message, r.digest...))...)
}

func (m *Manager) validFailureBinding(token string, r record, activation int64, relay bool, now time.Time) (time.Time, bool) {
	if len(token) != base64.RawURLEncoding.EncodedLen(8+keySize) {
		return time.Time{}, false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(data) != 8+keySize {
		return time.Time{}, false
	}
	issued := int64(binary.BigEndian.Uint64(data))
	since := time.Unix(0, issued).UTC()
	if since.After(now) || now.Sub(since) > failureBindingLifetime ||
		r.Live != nil && r.Live.CheckedAt.After(since) || r.Relay != nil && r.Relay.CheckedAt.After(since) {
		return time.Time{}, false
	}
	return since, hmac.Equal(data, m.failureBinding(r, activation, relay, issued))
}
