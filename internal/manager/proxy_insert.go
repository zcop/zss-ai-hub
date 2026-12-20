package manager

import (
	"context"
	"crypto/rand"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
)

var ErrProxyConflict = errors.New("proxy configuration conflicts with the current catalog")

// Compare the actual destination and account. A changed password alone
// must never create a second copy of an existing endpoint.
type proxyIdentity struct {
	scheme, username string
	address          netip.AddrPort
}

func proxyKey(config ProxyConfig) (proxyIdentity, error) {
	u, err := url.Parse(config.URL)
	if err != nil || u.User != nil {
		return proxyIdentity{}, errInvalidProxyConfig
	}
	ip, err := netip.ParseAddr(config.IP)
	if err != nil {
		return proxyIdentity{}, errInvalidProxyConfig
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return proxyIdentity{}, errInvalidProxyConfig
	}
	return proxyIdentity{u.Scheme, config.Username, netip.AddrPortFrom(ip.Unmap(), uint16(n))}, nil
}

// ProxyConflicts reports duplicates against the catalog and earlier
// accepted rows. AddProxies repeats the check while saving.
func (m *Manager) ProxyConflicts(ctx context.Context, configs []ProxyConfig) ([]bool, error) {
	if m.db != nil {
		available, err := proxySchemaAvailable(ctx, m.db)
		if err != nil {
			return nil, err
		}
		if available {
			return proxyConflicts(ctx, m.db, configs)
		}
	}
	return proxyConflicts(ctx, nil, configs)
}

func proxyConflicts(ctx context.Context, q proxyRouteQuerier, configs []ProxyConfig) ([]bool, error) {
	names := make(map[string]bool)
	routes := make(map[proxyIdentity]bool)
	if q != nil {
		rows, err := q.QueryContext(ctx, "SELECT name,url,ip,username FROM outbound_proxies")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var c ProxyConfig
			if err := rows.Scan(&c.Name, &c.URL, &c.IP, &c.Username); err != nil {
				return nil, err
			}
			key, err := proxyKey(c)
			if err != nil {
				return nil, err
			}
			names[c.Name], routes[key] = true, true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	conflicts := make([]bool, len(configs))
	for i, c := range configs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, err := proxyKey(c)
		if err != nil {
			return nil, err
		}
		if c.Name != "" && names[c.Name] || routes[key] {
			conflicts[i] = true
			continue
		}
		names[c.Name], routes[key] = true, true
	}
	return conflicts, nil
}

// AddProxies is create-only. Recheck the preview under the catalog writer
// lock and allocate waiting seats only after every insert has succeeded.
func (m *Manager) AddProxies(ctx context.Context, configs []ProxyConfig) error {
	if len(configs) == 0 {
		return ErrProxyListEmpty
	}
	if m.db == nil {
		return errors.New("a writable catalog is required")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	conflicts, err := proxyConflicts(ctx, tx, configs)
	if err != nil {
		return err
	}
	if slices.Contains(conflicts, true) {
		return ErrProxyConflict
	}
	stmt, err := tx.PrepareContext(ctx, insertProxy)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, config := range configs {
		c, err := validatedProxy(config)
		if err != nil {
			return err
		}
		if c.Pool == "" {
			c.Pool = "manual"
		}
		if _, err := stmt.ExecContext(ctx, rand.Text(), c.Name, c.URL, c.IP, c.Username, c.Password, c.Pool, c.Seats, c.MaxConcurrent); err != nil {
			return err
		}
	}
	if err := fillProxySeats(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}
