package manager

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"zss.local/zai/internal/proxy"
)

// ProxyConfig is private input. The URL cannot contain credentials.
type ProxyConfig struct {
	Name           string
	URL            string `json:"-"`
	IP             string
	Pool           string
	Username       string `json:"-"`
	Password       string `json:"-"`
	Seats          int
	MaxConcurrent  int // Zero allows unlimited requests independently of the seat count.
	CredentialsSet bool
	// ConfigureProxy retains the stored values for omitted CLI options on edit.
	KeepSeats         bool
	KeepMaxConcurrent bool
}

func (ProxyConfig) String() string   { return "[private proxy configuration]" }
func (ProxyConfig) GoString() string { return "[private proxy configuration]" }

type ProxyEndpoint struct {
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	IP             string     `json:"ip"`
	Pool           string     `json:"pool"`
	Seats          int        `json:"seats"`
	MaxConcurrent  int        `json:"max_concurrent"`
	Members        int        `json:"members"`
	Enabled        bool       `json:"enabled"`
	Available      bool       `json:"available"`
	Status         string     `json:"status"`
	RetryAt        *time.Time `json:"retry_at,omitempty"`
	HasCredentials bool       `json:"has_credentials"`
	// Changes made after a dashboard review must invalidate the edit,
	// including removing and adding a different proxy with the same name.
	id          string
	revision    int64
	memberQueue string
}

var (
	errInvalidProxyName   = errors.New("invalid outbound proxy name")
	errUnknownProxy       = errors.New("outbound proxy does not exist")
	ErrProxySeatsOccupied = errors.New("outbound proxy already has more assigned profiles than the requested seat limit")
	ErrProxyPoolOccupied  = errors.New("remove the outbound proxy's profile assignments before changing its pool")
	errInvalidProxyConfig = errors.New("invalid outbound proxy configuration")
	errDynamicProxySeats  = errors.New("a dynamic outbound proxy cannot hold fixed profile seats")
)

type proxyRowScanner interface{ Scan(...any) error }

const proxyEndpointQuery = `SELECT p.id,p.revision,p.name,p.url,p.ip,p.pool,p.seats,p.max_concurrent,p.enabled,p.retry_at,
	(length(p.username)<>0 OR length(p.password)<>0),
	(SELECT count(*) FROM profile_proxy_assignments AS a WHERE a.proxy_id=p.id),
	COALESCE((SELECT group_concat(a.queue_id ORDER BY a.queue_id) FROM profile_proxy_assignments AS a WHERE a.proxy_id=p.id),'')
	FROM outbound_proxies AS p`

const insertProxy = `INSERT INTO outbound_proxies(id,name,url,ip,username,password,pool,seats,max_concurrent)
	VALUES(?,?,?,?,?,?,?,?,?)`

func scanProxyEndpoint(row proxyRowScanner, now int64) (ProxyEndpoint, error) {
	var endpoint ProxyEndpoint
	var retryAt int64
	err := row.Scan(&endpoint.id, &endpoint.revision, &endpoint.Name, &endpoint.URL, &endpoint.IP, &endpoint.Pool, &endpoint.Seats, &endpoint.MaxConcurrent,
		&endpoint.Enabled, &retryAt, &endpoint.HasCredentials, &endpoint.Members, &endpoint.memberQueue)
	endpoint.Available = endpoint.Enabled && retryAt <= now
	if !endpoint.Enabled {
		endpoint.Status = "disabled"
	} else if retryAt > now {
		endpoint.Status = "cooldown"
		t := time.UnixMilli(retryAt).UTC()
		endpoint.RetryAt = &t
	} else {
		endpoint.Status = "ready"
	}
	return endpoint, err
}

func readProxyEndpoint(ctx context.Context, tx *sql.Tx, name string) (ProxyEndpoint, error) {
	return scanProxyEndpoint(tx.QueryRowContext(ctx, proxyEndpointQuery+" WHERE p.name=?", name), time.Now().UnixMilli())
}

func (p ProxyEndpoint) checkSeats(pool string, seats int) error {
	if p.Members > 0 && pool != p.Pool {
		return ErrProxyPoolOccupied
	}
	if p.Members > seats {
		return ErrProxySeatsOccupied
	}
	return nil
}

func validatedProxy(config ProxyConfig) (ProxyConfig, error) {
	if !profileName.MatchString(config.Name) {
		return ProxyConfig{}, errInvalidProxyName
	}
	if config.Pool != "" && config.Pool != "manual" && config.Pool != "auto-fill" && config.Pool != "dynamic" {
		return ProxyConfig{}, errInvalidProxyAssignment
	}
	endpoint, err := url.Parse(config.URL)
	if err != nil || endpoint.User != nil || config.Seats < 1 ||
		strings.ContainsAny(config.Username+config.Password, "\r\n\x00") ||
		len(config.Username) > 255 || len(config.Password) > 255 {
		return ProxyConfig{}, errInvalidProxyConfig
	}
	if config.Username == "" && config.Password != "" {
		return ProxyConfig{}, errInvalidProxyConfig
	}
	if config.Username != "" {
		endpoint.User = url.UserPassword(config.Username, config.Password)
	}
	if err := proxy.Validate(proxy.Config{ID: config.Name, URL: endpoint.String(), IP: config.IP, MaxConcurrent: config.MaxConcurrent, Revision: 1}); err != nil {
		return ProxyConfig{}, err
	}
	endpoint.User = nil
	config.URL = endpoint.String()
	return config, nil
}

// ConfigureProxy updates the route and retires its previous revision. Existing
// member profiles keep their seats. Credentials are retained unless supplied.
func (m *Manager) ConfigureProxy(ctx context.Context, config ProxyConfig) (ProxyEndpoint, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return ProxyEndpoint{}, err
	}
	defer tx.Rollback()
	previous, err := readProxyEndpoint(ctx, tx, config.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProxyEndpoint{}, err
	}
	if err == nil {
		if config.KeepSeats {
			config.Seats = previous.Seats
		}
		if config.KeepMaxConcurrent {
			config.MaxConcurrent = previous.MaxConcurrent
		}
	}
	if config.Pool == "" {
		config.Pool = previous.Pool
		if config.Pool == "" {
			config.Pool = "manual"
		}
	}
	if err := previous.checkSeats(config.Pool, config.Seats); err != nil {
		return ProxyEndpoint{}, err
	}
	if !config.CredentialsSet && config.Username == "" && config.Password == "" && previous.HasCredentials {
		if err := tx.QueryRowContext(ctx, "SELECT username,password FROM outbound_proxies WHERE name=?", config.Name).
			Scan(&config.Username, &config.Password); err != nil {
			return ProxyEndpoint{}, err
		}
	}
	config, err = validatedProxy(config)
	if err != nil {
		return ProxyEndpoint{}, err
	}
	_, err = tx.ExecContext(ctx, insertProxy+`
		ON CONFLICT(name) DO UPDATE SET url=excluded.url,ip=excluded.ip,username=excluded.username,
			password=excluded.password,pool=excluded.pool,seats=excluded.seats,max_concurrent=excluded.max_concurrent,
			revision=outbound_proxies.revision+1,retry_at=0`,
		rand.Text(), config.Name, config.URL, config.IP, config.Username, config.Password, config.Pool, config.Seats, config.MaxConcurrent)
	if err != nil {
		return ProxyEndpoint{}, err
	}
	if err := fillProxySeats(ctx, tx); err != nil {
		return ProxyEndpoint{}, err
	}
	result, err := readProxyEndpoint(ctx, tx, config.Name)
	if err != nil {
		return ProxyEndpoint{}, err
	}
	return result, tx.Commit()
}

func (m *Manager) SetProxyEnabled(ctx context.Context, name string, enabled bool) error {
	return m.editProxyEndpoint(ctx, name, "UPDATE outbound_proxies SET enabled=?,revision=revision+1,retry_at=0 WHERE name=?", enabled, name)
}

// ChangeProxyPolicy edits only routing settings on the reviewed endpoint.
// Keep its existing retry deadline, address and credentials unchanged.
func (m *Manager) ChangeProxyPolicy(ctx context.Context, expected ProxyEndpoint, pool string, seats, concurrent int, enabled bool) error {
	if pool == "" {
		return errInvalidProxyAssignment
	}
	if m.db == nil || expected.id == "" {
		return ErrProxyConflict
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := readProxyEndpoint(ctx, tx, expected.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrProxyConflict
	}
	if err != nil {
		return err
	}
	// The retry delay can change without an edit. Check the seat holders
	// themselves, since one member can replace another with no count change.
	expected.Available = current.Available
	expected.Status, expected.RetryAt = current.Status, current.RetryAt
	if current != expected {
		return ErrProxyConflict
	}
	if err := current.checkSeats(pool, seats); err != nil {
		return err
	}
	if _, err := validatedProxy(ProxyConfig{Name: current.Name, URL: current.URL, IP: current.IP,
		Pool: pool, Seats: seats, MaxConcurrent: concurrent}); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE outbound_proxies SET pool=?,seats=?,max_concurrent=?,
		enabled=?,revision=revision+1 WHERE id=?`, pool, seats, concurrent, enabled, current.id); err != nil {
		return err
	}
	if err := fillProxySeats(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Removal frees seats while retaining each profile's requirement for a proxy.
func (m *Manager) RemoveProxy(ctx context.Context, name string) error {
	return m.editProxyEndpoint(ctx, name, "DELETE FROM outbound_proxies WHERE name=?", name)
}

func (m *Manager) editProxyEndpoint(ctx context.Context, name, query string, args ...any) error {
	if !profileName.MatchString(name) {
		return errInvalidProxyName
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errUnknownProxy
	}
	if err := fillProxySeats(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ProxyEndpoints reports redacted settings and passive reachability state. It
// works against a read-only, pre-proxy catalog without migrating it.
func (m *Manager) ProxyEndpoints(ctx context.Context) ([]ProxyEndpoint, error) {
	endpoints := []ProxyEndpoint{}
	if m.db == nil {
		return endpoints, ctx.Err()
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if configured, err := proxySchemaAvailable(ctx, tx); err != nil || !configured {
		return endpoints, err
	}
	return readProxyEndpoints(ctx, tx, time.Now().UnixMilli())
}

func readProxyEndpoints(ctx context.Context, tx *sql.Tx, now int64) ([]ProxyEndpoint, error) {
	endpoints := []ProxyEndpoint{}
	rows, err := tx.QueryContext(ctx, proxyEndpointQuery+" ORDER BY p.name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		endpoint, err := scanProxyEndpoint(rows, now)
		if err != nil {
			return nil, err
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints, rows.Err()
}

func proxySchemaAvailable(ctx context.Context, q rowQuerier) (bool, error) {
	var configured bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='outbound_proxies')").Scan(&configured)
	return configured, err
}
