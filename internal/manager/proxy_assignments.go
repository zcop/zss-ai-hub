package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ProxyAssignment struct {
	Profile   string `json:"profile"`
	Mode      string `json:"mode"`
	Proxy     string `json:"proxy,omitempty"`
	Available bool   `json:"available"`
	Fallback  bool   `json:"direct_fallback"`
}

var (
	errInvalidProxyAssignment = errors.New("choose direct, manual, auto-fill or dynamic proxy routing")
	ErrProxySeatsFull         = errors.New("outbound proxy has no free profile seats")
	ErrProxyDaemonRunning     = errors.New("stop this profile's daemon before requiring a proxy")
)

// AssignProxy changes only an explicit assignment. Auto-fill profiles retain
// their seats when more profiles are added and while disabled or depleted.
// No row means direct. A missing endpoint on a required row stays required.
func (m *Manager) AssignProxy(ctx context.Context, ref, mode, name string) (ProxyAssignment, error) {
	return m.assignProxy(ctx, ref, mode, name, nil, nil)
}

// ChangeProxyRoute applies the reviewed assignment to the same profile and
// destination. Manual assignment requires an endpoint from the overview.
func (m *Manager) ChangeProxyRoute(ctx context.Context, expected ProxyProfile, mode string, endpoint *ProxyEndpoint) (ProxyAssignment, error) {
	if expected.ID == "" || (mode == "manual") != (endpoint != nil) {
		return ProxyAssignment{}, errInvalidProxyAssignment
	}
	var name string
	if endpoint != nil {
		name = endpoint.Name
	}
	return m.assignProxy(ctx, "@"+expected.ID, mode, name, &expected, endpoint)
}

func (m *Manager) assignProxy(ctx context.Context, ref, mode, name string, expected *ProxyProfile, endpoint *ProxyEndpoint) (ProxyAssignment, error) {
	if mode == "manual" {
		if !profileName.MatchString(name) {
			return ProxyAssignment{}, errInvalidProxyName
		}
	} else if name != "" || mode != "direct" && mode != "auto-fill" && mode != "dynamic" {
		return ProxyAssignment{}, errInvalidProxyAssignment
	}
	if m.db == nil {
		return ProxyAssignment{}, ErrProfileUnavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return ProxyAssignment{}, err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return ProxyAssignment{}, err
	}
	if expected != nil {
		if err := expected.checkCurrent(ctx, tx, m.provider.ID()); err != nil {
			return ProxyAssignment{}, err
		}
	}
	r, err := m.proxyProfile(tx, ref)
	if err != nil {
		return ProxyAssignment{}, err
	}
	if r.busy(time.Now()) {
		return ProxyAssignment{}, ErrProfileBusy
	}
	if mode != "direct" {
		state := daemonState(ctx, m.provider, r.home)
		if state != "stopped" && state != "unsupported" {
			return ProxyAssignment{}, ErrProxyDaemonRunning
		}
	}

	switch mode {
	case "direct":
		_, err = tx.ExecContext(ctx, "DELETE FROM profile_proxy_assignments WHERE profile_id=?", r.ID)
	case "manual":
		var id, pool string
		var revision int64
		var occupied, seats int
		err = tx.QueryRowContext(ctx, `SELECT p.id,p.revision,p.pool,p.seats,(
			SELECT count(*) FROM profile_proxy_assignments AS a WHERE a.proxy_id=p.id AND a.profile_id<>?)
			FROM outbound_proxies AS p WHERE p.name=?`, r.ID, name).Scan(&id, &revision, &pool, &seats, &occupied)
		if errors.Is(err, sql.ErrNoRows) {
			if endpoint != nil {
				return ProxyAssignment{}, ErrProxyConflict
			}
			return ProxyAssignment{}, errUnknownProxy
		}
		if err != nil {
			return ProxyAssignment{}, err
		}
		if endpoint != nil && (endpoint.id != id || endpoint.revision != revision) {
			return ProxyAssignment{}, ErrProxyConflict
		}
		if pool == "dynamic" {
			return ProxyAssignment{}, errDynamicProxySeats
		}
		if occupied >= seats {
			return ProxyAssignment{}, ErrProxySeatsFull
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO profile_proxy_assignments(profile_id,mode,proxy_id) VALUES(?,'manual',?)
			ON CONFLICT(profile_id) DO UPDATE SET mode='manual',proxy_id=excluded.proxy_id`, r.ID, id)
	case "auto-fill":
		// Queue order starts on entry to auto-fill. Reapplying that mode
		// preserves both the assigned seat and the original queue position.
		_, err = tx.ExecContext(ctx, `INSERT INTO profile_proxy_assignments(profile_id,mode) VALUES(?,'auto-fill')
			ON CONFLICT(profile_id) DO UPDATE SET mode='auto-fill',queue_id=excluded.queue_id,proxy_id=(
				SELECT id FROM outbound_proxies WHERE id=profile_proxy_assignments.proxy_id AND pool='auto-fill'
			) WHERE profile_proxy_assignments.mode<>'auto-fill'`, r.ID)
	case "dynamic":
		_, err = tx.ExecContext(ctx, `INSERT INTO profile_proxy_assignments(profile_id,mode) VALUES(?,'dynamic')
			ON CONFLICT(profile_id) DO UPDATE SET mode='dynamic',proxy_id=NULL`, r.ID)
	}
	if err != nil {
		return ProxyAssignment{}, err
	}
	if err := fillProxySeats(ctx, tx); err != nil {
		return ProxyAssignment{}, err
	}
	assignment, err := readProxyAssignment(ctx, tx, r.ID, r.Name)
	if err != nil {
		return ProxyAssignment{}, err
	}
	return assignment, tx.Commit()
}

func (m *Manager) ProfileProxy(ctx context.Context, ref string) (ProxyAssignment, error) {
	if m.db == nil {
		return ProxyAssignment{}, ErrProfileUnavailable
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProxyAssignment{}, err
	}
	defer tx.Rollback()
	name, id, err := splitProfileRef(ref)
	if err != nil {
		return ProxyAssignment{}, err
	}
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return ProxyAssignment{}, err
	}
	query := "SELECT id,name FROM profiles WHERE provider=?"
	if version >= 2 {
		query += " AND removed_at IS NULL"
	}
	var refValue string
	if id != "" {
		query += " AND id=?"
		refValue = id
	} else if name != "" {
		query += " AND name=?"
		refValue = name
	} else {
		return ProxyAssignment{}, ErrProfileUnavailable
	}
	if err := tx.QueryRowContext(ctx, query, m.provider.ID(), refValue).Scan(&id, &name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ProxyAssignment{}, ErrProfileUnavailable
		}
		return ProxyAssignment{}, err
	}
	if configured, err := proxySchemaAvailable(ctx, tx); err != nil || !configured {
		return ProxyAssignment{Profile: name, Mode: "direct", Available: true}, err
	}
	assignment, err := readProxyAssignment(ctx, tx, id, name)
	if err != nil {
		return ProxyAssignment{}, err
	}
	assignment.Fallback, err = m.proxyFallbackAllowed(ctx, tx)
	if assignment.Mode == "direct" {
		assignment.Fallback = false
	}
	return assignment, err
}

func (m *Manager) proxyProfile(q rowQuerier, ref string) (record, error) {
	name, id, err := splitProfileRef(ref)
	if err != nil {
		return record{}, err
	}
	if id != "" {
		return m.lookupID(q, id)
	}
	if name != "" {
		return m.lookup(q, name)
	}
	return record{}, ErrProfileUnavailable
}

const proxyAssignmentColumns = `COALESCE(a.mode,'direct'),COALESCE(p.name,''),CASE
	WHEN a.mode IS NULL THEN 1
	WHEN a.mode='dynamic' THEN EXISTS(SELECT 1 FROM outbound_proxies WHERE pool='dynamic' AND enabled=1 AND retry_at<=?)
	ELSE COALESCE(p.enabled=1 AND p.retry_at<=?,0) END`

func readProxyAssignment(ctx context.Context, q rowQuerier, profileID, profileName string) (ProxyAssignment, error) {
	result := ProxyAssignment{Profile: profileName}
	now := time.Now().UnixMilli()
	err := q.QueryRowContext(ctx, `SELECT `+proxyAssignmentColumns+`
		FROM profile_proxy_assignments AS a LEFT JOIN outbound_proxies AS p ON a.proxy_id=p.id
		WHERE a.profile_id=?`, now, now, profileID).Scan(&result.Mode, &result.Proxy, &result.Available)
	if errors.Is(err, sql.ErrNoRows) {
		result.Mode, result.Available = "direct", true
		err = nil
	}
	return result, err
}

// Check saved route availability for selection without reserving a
// connection or moving the dynamic selector to its next endpoint.
func (m *Manager) proxyReady(ctx context.Context, q rowQuerier, profileID string) (bool, error) {
	assignment, err := readProxyAssignment(ctx, q, profileID, "")
	return assignment.Available, err
}

// Auto-fill allocates only vacancies. Profiles are selected by the order
// they joined the queue. Proxy names provide a predictable fill order.
func fillProxySeats(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,free FROM (
		SELECT p.id,p.name,p.seats-(SELECT count(*) FROM profile_proxy_assignments AS a WHERE a.proxy_id=p.id) AS free
		FROM outbound_proxies AS p WHERE p.enabled=1 AND p.pool='auto-fill'
	) WHERE free>0 ORDER BY name`)
	if err != nil {
		return err
	}
	type vacancy struct {
		id    string
		seats int
	}
	var vacancies []vacancy
	for rows.Next() {
		var slot vacancy
		if err := rows.Scan(&slot.id, &slot.seats); err != nil {
			rows.Close()
			return err
		}
		vacancies = append(vacancies, slot)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, slot := range vacancies {
		if _, err := tx.ExecContext(ctx, `UPDATE profile_proxy_assignments SET proxy_id=? WHERE queue_id IN (
			SELECT a.queue_id FROM profile_proxy_assignments AS a JOIN profiles AS p ON p.id=a.profile_id
			WHERE a.mode='auto-fill' AND a.proxy_id IS NULL AND p.removed_at IS NULL
			ORDER BY a.queue_id LIMIT ?
		)`, slot.id, slot.seats); err != nil {
			return err
		}
	}
	return nil
}
