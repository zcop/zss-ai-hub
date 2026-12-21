package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ProxyOverview is a passive, credential-free view of saved routing policy.
// Available describes the enabled state and retry delay at the time of the read.
type ProxyOverview struct {
	Endpoints []ProxyEndpoint
	Profiles  []ProxyProfile
	Default   string
}

type ProxyProfile struct {
	ProxyAssignment
	ID      string
	Active  bool
	Enabled bool

	queueID  int64
	proxyID  string
	revision int64
}

const proxyProfilesQuery = `SELECT f.id,f.name,f.enabled,active.profile_id IS NOT NULL,` + proxyAssignmentColumns + `,
	COALESCE(a.queue_id,0), COALESCE(p.id,''), COALESCE(p.revision,0)
	FROM profiles f
	LEFT JOIN active_profiles active ON active.profile_id=f.id
	LEFT JOIN profile_proxy_assignments a ON a.profile_id=f.id
	LEFT JOIN outbound_proxies p ON p.id=a.proxy_id
	WHERE f.provider=? AND f.removed_at IS NULL`

func (p *ProxyProfile) scan(row proxyRowScanner) error {
	return row.Scan(&p.ID, &p.Profile, &p.Enabled, &p.Active, &p.Mode, &p.Proxy, &p.Available,
		&p.queueID, &p.proxyID, &p.revision)
}

// Re-read under the writer lock. A retry timer expiring is not a policy edit.
func (p ProxyProfile) checkCurrent(ctx context.Context, tx *sql.Tx, provider string) error {
	now := time.Now().UnixMilli()
	var current ProxyProfile
	err := current.scan(tx.QueryRowContext(ctx, proxyProfilesQuery+" AND f.id=?", now, now, provider, p.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrProxyConflict
	}
	if err != nil {
		return err
	}
	p.Available = current.Available
	if p != current {
		return ErrProxyConflict
	}
	return nil
}

// ProxyOverview reads the roster, endpoint counters and default from one
// snapshot, without dialing an endpoint or advancing dynamic selection.
func (m *Manager) ProxyOverview(ctx context.Context) (ProxyOverview, error) {
	result := ProxyOverview{Default: "direct", Endpoints: []ProxyEndpoint{}, Profiles: []ProxyProfile{}}
	if m.db == nil {
		return result, ctx.Err()
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProxyOverview{}, err
	}
	defer tx.Rollback()
	result.Default, err = proxyDefault(ctx, tx, m.provider.ID())
	if err != nil {
		return ProxyOverview{}, err
	}
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return ProxyOverview{}, err
	}
	now := time.Now().UnixMilli()
	fallback, err := m.proxyFallbackAllowed(ctx, tx)
	if err != nil {
		return ProxyOverview{}, err
	}
	query := proxyProfilesQuery
	args := []any{now, now, m.provider.ID()}
	if version < 13 {
		// Read-only previews can open catalogs that predate outbound routing.
		query = `SELECT f.id,f.name,f.enabled,0,'direct','',1,0,'',0 FROM profiles f WHERE f.provider=?`
		if version >= 2 {
			query = `SELECT f.id,f.name,f.enabled,active.profile_id IS NOT NULL,'direct','',1,0,'',0
				FROM profiles f LEFT JOIN active_profiles active ON active.profile_id=f.id
				WHERE f.provider=? AND f.removed_at IS NULL`
		}
		args = []any{m.provider.ID()}
	} else {
		result.Endpoints, err = readProxyEndpoints(ctx, tx, now)
		if err != nil {
			return ProxyOverview{}, err
		}
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY f.name", args...)
	if err != nil {
		return ProxyOverview{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var p ProxyProfile
		if err := p.scan(rows); err != nil {
			return ProxyOverview{}, err
		}
		p.Fallback = fallback && p.Mode != "direct"
		result.Profiles = append(result.Profiles, p)
	}
	return result, rows.Err()
}
