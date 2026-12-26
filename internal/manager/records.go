package manager

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"zss.local/zai/internal/manager/provider"
)

type record struct {
	Profile
	home, credential        string
	digest, identity        []byte
	busyUntil               *time.Time
	weeklyHint, weeklyProbe time.Time
	weeklyStart             time.Time
	weeklyCountdown         weeklyCountdownState
	deferWeeklyChecks       bool
	workerAlternate         bool
	poolFamilies            provider.QuotaFamilies
	// For the working login, home and credential point to the only grant
	// the client may rotate. Keep its private storage location separately.
	storage *profileStorage
}

// weeklyCountdownState tracks a full quota observation across refreshes. It
// is deliberately persisted in settings so a monitor restart cannot repeat
// the defensive prompt for the same provider window.
type weeklyCountdownState struct {
	ResetAt       *time.Time `json:"reset_at,omitempty"`
	ObservedAt    time.Time  `json:"observed_at"`
	SpanSeconds   int64      `json:"span_seconds,omitempty"`
	Refreshes     int        `json:"refreshes"`
	Anchored      bool       `json:"anchored"`
	DefensivePing bool       `json:"defensive_ping"`
}

type profileStorage struct {
	home, credential string
	digest           []byte
}

func (m *Manager) newRecord(name, home string) record {
	r := record{
		Profile: Profile{ID: rand.Text(), Provider: m.provider.ID(), Name: name, Enabled: true,
			RefreshIntervalSeconds: int64(DefaultRefreshInterval / time.Second)},
		home: home, credential: m.provider.CredentialPath(home),
	}
	r.setFamilies(m.provider)
	return r
}

const profileQuery = `
	SELECT p.id, p.provider, p.name, p.enabled, p.home_path, p.credential_path,
		EXISTS(SELECT 1 FROM settings WHERE key=p.provider||'.priority.'||p.id AND value='true'),
		o.status, o.checked_at, o.auth_mode, o.file_digest, o.identity_digest,
		o.last_token_refresh, o.expires_at, p.removed_at, p.cooldown_until, a.profile_id IS NOT NULL,
		l.health, l.http_status, l.checked_at, l.next_check_at, l.retry_at, COALESCE(l.consecutive_failures, 0),
		q.snapshot, j.expires_at, rc.health, rc.http_status, rc.checked_at,
		w.home_path, w.credential_path, w.saved_digest, p.refresh_interval_seconds,
		(SELECT json_group_object(f.family,f.until_at) FROM family_holds f WHERE f.profile_id=p.id),
	COALESCE(hint.value,''), COALESCE(probe.value,''), COALESCE(weekly_start_setting.value,''), COALESCE(lim.value,''),
	COALESCE(countdown.value,''),
	COALESCE(worker_family.value,'')
	FROM profiles p JOIN credential_observations o ON p.id = o.profile_id
	LEFT JOIN active_profiles a ON a.provider=p.provider AND a.profile_id=p.id
	LEFT JOIN live_checks l ON p.id=l.profile_id
	LEFT JOIN relay_checks rc ON p.id=rc.profile_id
 LEFT JOIN quota_snapshots q ON p.id=q.profile_id
	LEFT JOIN usage_jobs j ON p.id=j.profile_id
	LEFT JOIN working_homes w ON p.provider=w.provider AND p.id=w.profile_id
	LEFT JOIN settings hint ON hint.key=p.provider||'.weekly_reset_hint'
	LEFT JOIN settings probe ON probe.key=p.provider||'.weekly_probe.'||p.id
	LEFT JOIN settings weekly_start_setting ON weekly_start_setting.key=p.provider||'.weekly_start.'||p.id
	LEFT JOIN settings countdown ON countdown.key=p.provider||'.weekly_countdown.'||p.id
	LEFT JOIN settings lim ON l.http_status=429 AND lim.key=p.provider||'.limit.'||p.id
	LEFT JOIN settings worker_family ON worker_family.key=p.provider||'.worker_family'
	WHERE p.provider = ?`

func scanRecord(adapter Provider, row interface{ Scan(...any) error }) (record, error) {
	var r record
	var health, snapshot, relayHealth sql.NullString
	var relayStatus sql.NullInt64
	var relayTime sql.NullTime
	var status sql.NullInt64
	var checked, next sql.NullTime
	var retry *time.Time
	var failures int
	var workHome, workCredential sql.NullString
	var storedDigest []byte
	var holds, hint, probe, start, limit, countdown, family string
	err := row.Scan(&r.ID, &r.Provider, &r.Name, &r.Enabled, &r.home, &r.credential, &r.Priority,
		&r.Status, &r.CheckedAt, &r.AuthMode, &r.digest, &r.identity,
		&r.LastTokenRefresh, &r.ExpiresAt, &r.RemovedAt, &r.CooldownUntil, &r.Active,
		&health, &status, &checked, &next, &retry, &failures, &snapshot, &r.busyUntil, &relayHealth, &relayStatus, &relayTime,
		&workHome, &workCredential, &storedDigest, &r.RefreshIntervalSeconds, &holds, &hint, &probe, &start, &limit, &countdown, &family)
	if err != nil {
		return record{}, err
	}
	r.setFamilies(adapter)
	if hint != "" {
		r.weeklyHint, _ = time.Parse(time.RFC3339Nano, hint)
	}
	if probe != "" {
		r.weeklyProbe, _ = time.Parse(time.RFC3339Nano, probe)
	}
	if start != "" {
		r.weeklyStart, _ = time.Parse(time.RFC3339Nano, start)
	}
	if countdown != "" {
		_ = json.Unmarshal([]byte(countdown), &r.weeklyCountdown)
	}
	if workHome.Valid {
		r.storage = &profileStorage{home: r.home, credential: r.credential, digest: storedDigest}
		r.home, r.credential = workHome.String, workCredential.String
	}
	if relayHealth.Valid {
		r.Relay = &RelayCheck{Health: relayHealth.String, HTTPStatus: int(relayStatus.Int64), CheckedAt: relayTime.Time}
	}
	if health.Valid {
		r.Live = &LiveCheck{Health: health.String, HTTPStatus: int(status.Int64), CheckedAt: checked.Time, NextCheckAt: next.Time, RetryAt: retry, ConsecutiveFailures: failures}
		var detail limitObservation
		if limit != "" && json.Unmarshal([]byte(limit), &detail) == nil {
			r.Live.applyLimit(detail)
		}
	}
	if snapshot.Valid && json.Unmarshal([]byte(snapshot.String), &r.Quota) != nil {
		return record{}, errors.New("invalid saved quota observation")
	}
	r.restoreRankingBalances(adapter)
	if family != "" {
		if err := r.setWorkerFamily(adapter, family); err != nil {
			return record{}, err
		}
	}
	if holds != "{}" && json.Unmarshal([]byte(holds), &r.FamilyHolds) != nil {
		return record{}, errors.New("invalid saved family hold")
	}
	return r, nil
}

func (r record) display() Profile {
	return r.displayAt(time.Now())
}

func (r record) displayAt(now time.Time) Profile {
	p := r.Profile
	if !p.cooling(now) {
		p.CooldownUntil = nil
	}
	for family, until := range p.FamilyHolds {
		if !until.After(now) {
			delete(p.FamilyHolds, family)
		}
	}
	p.Role, p.Health = p.role(), p.health(now)
	// Keep an account action visible alongside a temporary hold. The
	// hold still blocks selection until it expires or is cleared.
	if p.Status == "saved" && r.workerAccessDenied() {
		p.Health = p.Live.Health
	}
	if next := r.scheduledCheckAt(now); p.Live != nil && !next.Equal(p.Live.NextCheckAt) {
		live := *p.Live
		live.NextCheckAt = next
		p.Live = &live
	}
	// Do not pass off metadata from a previous good check as current.
	if p.Status != "saved" {
		p.AuthMode, p.LastTokenRefresh, p.ExpiresAt = "", nil, nil
	}
	return p
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func (m *Manager) records(q querier, removed bool) ([]record, error) {
	rows, err := q.Query(profileQuery+" AND (p.removed_at IS NOT NULL)=? ORDER BY p.name", m.provider.ID(), removed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []record
	for rows.Next() {
		r, err := scanRecord(m.provider, rows)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}

func (m *Manager) lookup(q rowQuerier, name string) (record, error) {
	row := q.QueryRow(profileQuery+" AND p.removed_at IS NULL AND p.name = ?", m.provider.ID(), name)
	r, err := scanRecord(m.provider, row)
	if errors.Is(err, sql.ErrNoRows) {
		return record{}, fmt.Errorf("profile %q does not exist", name)
	}
	return r, err
}

func (m *Manager) lookupID(q rowQuerier, id string) (record, error) {
	r, err := scanRecord(m.provider, q.QueryRow(profileQuery+" AND p.id=? AND p.removed_at IS NULL", m.provider.ID(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return record{}, ErrProfileUnavailable
	}
	return r, err
}

func (r record) insert(tx *sql.Tx) error {
	_, err := tx.Exec(`INSERT INTO profiles (id, provider, name, home_path, credential_path, enabled, refresh_interval_seconds)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Provider, r.Name, r.home, r.credential, r.Enabled, r.RefreshIntervalSeconds)
	if err != nil {
		return fmt.Errorf("register profile %q: %w", r.Name, err)
	}
	if err := r.enrollInProxyPool(tx); err != nil {
		return err
	}
	return r.saveObservation(tx)
}

func (r record) saveObservation(tx *sql.Tx) error {
	_, err := tx.Exec(`INSERT INTO credential_observations
		(profile_id, status, checked_at, auth_mode, file_digest, identity_digest, last_token_refresh, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id) DO UPDATE SET
			status=excluded.status, checked_at=excluded.checked_at, auth_mode=excluded.auth_mode,
			file_digest=excluded.file_digest, identity_digest=excluded.identity_digest,
			last_token_refresh=excluded.last_token_refresh, expires_at=excluded.expires_at`,
		r.ID, r.Status, r.CheckedAt.UTC(), r.AuthMode, r.digest, r.identity, r.LastTokenRefresh, r.ExpiresAt)
	return err
}
