package manager

import (
	"database/sql"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"zss.local/zai/internal/proxy"
)

// Status describes the local file. Role and Health are independent.
type Profile struct {
	QuotaFamily            string               `json:"quota_family,omitempty"`
	FamilyHolds            map[string]time.Time `json:"family_holds,omitempty"`
	RefreshIntervalSeconds int64                `json:"refresh_interval_seconds"`
	CooldownUntil          *time.Time           `json:"cooldown_until,omitempty"`
	Active                 bool                 `json:"active"`
	RemovedAt              *time.Time           `json:"removed_at,omitempty"`
	Role                   string               `json:"role"`
	Health                 string               `json:"health"`
	Relay                  *RelayCheck          `json:"relay,omitempty"`
	Live                   *LiveCheck           `json:"live,omitempty"`
	Quota                  *Quota               `json:"quota,omitempty"`
	ID                     string               `json:"id"`
	Provider               string               `json:"provider"`
	Name                   string               `json:"name"`
	Enabled                bool                 `json:"enabled"`
	Priority               bool                 `json:"priority"`
	Status                 string               `json:"status"`
	AuthMode               string               `json:"auth_mode,omitempty"`
	CheckedAt              time.Time            `json:"checked_at"`
	LastTokenRefresh       *time.Time           `json:"last_token_refresh,omitempty"`
	ExpiresAt              *time.Time           `json:"expires_at,omitempty"`
}

type Manager struct {
	root                   string
	provider               Provider
	db                     *sql.DB
	key                    []byte
	relayRunning           func(string) (bool, error)
	relayRetry             chan struct{}
	outbound               *proxy.Dispatcher
	proxyRoundRobin        atomic.Uint64
	pendingWorkerSelection atomic.Bool
}

func New(root string, provider Provider) (*Manager, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	db, err := openCatalog(root)
	if err != nil {
		return nil, err
	}
	m := &Manager{root: root, provider: provider, db: db, relayRetry: make(chan struct{}, 1), outbound: proxy.NewDispatcher()}
	if err := m.initialize(); err != nil {
		db.Close()
		return nil, err
	}
	if err := m.recoverSwitch(); err != nil {
		db.Close()
		return nil, err
	}
	return m, nil
}

// Root is the resolved manager directory shared with the optional monitor.
func (m *Manager) Root() string { return m.root }

func (m *Manager) DefaultHome() (string, error) {
	if m.db == nil {
		return m.provider.DefaultHome()
	}
	return m.configuredHome(m.db)
}

// SetRelayRunning lets the application supply its optional relay's local
// status check. Configure it before sharing the manager with other goroutines.
func (m *Manager) SetRelayRunning(check func(string) (bool, error)) {
	m.relayRunning = check
}

func (m *Manager) relayActive() bool {
	if m.relayRunning == nil {
		return false
	}
	running, err := m.relayRunning(m.root)
	return err == nil && running
}

func (m *Manager) Close() error {
	if m.outbound != nil {
		m.outbound.CloseIdleConnections()
	}
	if m.db == nil {
		return nil
	}
	return m.db.Close()
}

// RelayActive reports the current switch destination for UI hints only.
// The activation transaction always verifies service status independently.
func (m *Manager) RelayActive() bool { return m.relayActive() }
