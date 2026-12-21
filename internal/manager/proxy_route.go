package manager

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"time"

	"zss.local/zai/internal/proxy"
)

type proxyRouteQuerier interface {
	rowQuerier
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// ProxyRoute binds one operation to the selected profile's current route.
// A required route without an available endpoint returns a typed failure.
// Only profiles with explicit direct routing or no saved policy use direct.
func (m *Manager) ProxyRoute(ctx context.Context, profileID string) (proxy.Route, error) {
	if m.db == nil {
		return proxy.Route{}, ErrProfileUnavailable
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return proxy.Route{}, err
	}
	defer tx.Rollback()
	return m.proxyRoute(ctx, tx, profileID)
}

func (m *Manager) proxyRoute(ctx context.Context, q proxyRouteQuerier, profileID string) (proxy.Route, error) {
	var mode, endpoint string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(a.mode,'direct'),COALESCE(a.proxy_id,'')
		FROM profiles AS p LEFT JOIN profile_proxy_assignments AS a ON a.profile_id=p.id
		WHERE p.id=? AND p.provider=? AND p.removed_at IS NULL`, profileID, m.provider.ID()).Scan(&mode, &endpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return proxy.Route{}, ErrProfileUnavailable
	}
	if err != nil {
		return proxy.Route{}, err
	}
	if mode == "direct" {
		return proxy.Route{ProfileID: profileID}, nil
	}
	fallback, err := m.proxyFallbackAllowed(ctx, q)
	if err != nil {
		return proxy.Route{}, err
	}
	query := `SELECT id,url,ip,username,password,max_concurrent,revision FROM outbound_proxies
		WHERE enabled=1 AND retry_at<=?`
	args := []any{time.Now().UnixMilli()}
	if mode == "dynamic" {
		query += " AND pool='dynamic'"
	} else {
		query += " AND id=?"
		args = append(args, endpoint)
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY name", args...)
	if err != nil {
		return proxy.Route{}, err
	}
	defer rows.Close()
	var endpoints []proxy.Config
	for rows.Next() {
		config, err := scanProxyConfig(rows)
		if err != nil {
			return proxy.Route{}, err
		}
		endpoints = append(endpoints, config)
	}
	if err := rows.Err(); err != nil {
		return proxy.Route{}, err
	}
	if len(endpoints) == 0 {
		if fallback {
			return proxy.Route{ProfileID: profileID, DirectFallback: true}, nil
		}
		return proxy.Route{}, proxy.ErrProxyUnavailable
	}
	selected := 0
	if len(endpoints) > 1 {
		selected = int((m.proxyRoundRobin.Add(1) - 1) % uint64(len(endpoints)))
		// This check is advisory. RoundTrip acquires the request's slot
		// when it sends, so concurrent selections cannot exceed the cap.
		if m.outbound != nil {
			for offset := range endpoints {
				index := (selected + offset) % len(endpoints)
				route := proxy.Route{ProfileID: profileID, Proxy: &endpoints[index]}
				if m.outbound.Available(route) {
					return route, nil
				}
			}
		}
	}
	return proxy.Route{ProfileID: profileID, Proxy: &endpoints[selected]}, nil
}

func scanProxyConfig(row proxyRowScanner) (proxy.Config, error) {
	var config proxy.Config
	var username, password string
	if err := row.Scan(&config.ID, &config.URL, &config.IP, &username, &password, &config.MaxConcurrent, &config.Revision); err != nil {
		return proxy.Config{}, err
	}
	endpoint, err := url.Parse(config.URL)
	if err != nil || endpoint.User != nil {
		return proxy.Config{}, proxy.ErrProxyUnavailable
	}
	if username != "" {
		endpoint.User = url.UserPassword(username, password)
	}
	config.URL = endpoint.String()
	return config, nil
}

func (m *Manager) requiredProxy(ctx context.Context, q rowQuerier, profileID string) (bool, error) {
	var required bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM profile_proxy_assignments AS a JOIN profiles AS p ON p.id=a.profile_id
		WHERE p.id=? AND p.provider=? AND p.removed_at IS NULL
	)`, profileID, m.provider.ID()).Scan(&required)
	return required, err
}

// Require the catalog to still authorize this exact route revision. Checking
// a dynamic route does not select a new endpoint or disturb the current turn.
func (m *Manager) proxyRouteCurrent(ctx context.Context, q rowQuerier, route proxy.Route) (bool, error) {
	var current bool
	args := []any{route.ProfileID, m.provider.ID()}
	filter := "a.profile_id IS NULL"
	if route.Proxy != nil {
		filter = `EXISTS(SELECT 1 FROM outbound_proxies AS proxy
			WHERE proxy.id=? AND proxy.revision=? AND proxy.enabled=1 AND proxy.retry_at<=?
			AND ((a.mode='dynamic' AND proxy.pool='dynamic') OR a.proxy_id=proxy.id))`
		args = append(args, route.Proxy.ID, route.Proxy.Revision, time.Now().UnixMilli())
	} else if route.DirectFallback {
		allowed, err := m.proxyFallbackAllowed(ctx, q)
		if err != nil || !allowed {
			return false, err
		}
		filter = "a.mode IS NOT NULL AND a.mode <> 'direct'"
	}
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM profiles AS p LEFT JOIN profile_proxy_assignments AS a ON a.profile_id=p.id
		WHERE p.id=? AND p.provider=? AND p.removed_at IS NULL AND `+filter+")", args...).Scan(&current)
	return current, err
}

const proxyFailureCooldown = 30 * time.Second

// ReportProxyFailure accepts only a typed egress failure from the caller.
// A stale request cannot quarantine the current route after a proxy edit.
func (m *Manager) ReportProxyFailure(ctx context.Context, route proxy.Route) error {
	if route.Proxy == nil {
		return nil
	}
	retryAt := time.Now().Add(proxyFailureCooldown).UnixMilli()
	_, err := m.db.ExecContext(ctx, `UPDATE outbound_proxies SET retry_at=max(retry_at,?) WHERE id=? AND revision=?`,
		retryAt, route.Proxy.ID, route.Proxy.Revision)
	return err
}
