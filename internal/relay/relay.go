// Package relay serves authenticated model requests for attached clients.
// All profile decisions, credential coordination and health policy stay in the manager.
package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
)

// Only a private Unix socket can attach a client or stop the service.
// An attached client can request a small set of manager operations through
// a standalone //zai turn. It cannot supply arbitrary CLI arguments.
type Backend interface {
	RelayGrant(context.Context) (manager.RelayGrant, error)
	RetryRelayAuth(context.Context, manager.RelayGrant, time.Time) (manager.RelayGrant, error)
	RetryRelayGateway(context.Context, manager.RelayBinding, int, time.Time) (manager.RelayGrant, error)
	RetryRelayQuota(context.Context, manager.RelayBinding, time.Time, *time.Time) (manager.RelayGrant, error)
	ProbeRelayQuota(context.Context, manager.RelayBinding, time.Time, *time.Time) (manager.RelayGrant, bool)
	ReportRelay(context.Context, manager.RelayBinding, int, time.Time, *time.Time) error
	ReportRelayQuotaRejection(context.Context, manager.RelayBinding, time.Time, *time.Time) error
	ReportRelayStreamFailure(context.Context, manager.RelayBinding, string, time.Time, *time.Time) error
	DashboardSnapshot(context.Context) (manager.DashboardSnapshot, error)
	CheckUsageByID(context.Context, string) (manager.Profile, error)
	SwitchRelay(context.Context, string) (manager.Profile, error)
	RelayRefill(context.Context, string, string, bool) (manager.RefillResult, error)
}

type Provider interface {
	RelayInput(raw []byte, compact bool, headers http.Header) (clean []byte, command string, local bool, err error)
	RelayReply(text string) []byte
	RelayRequest(context.Context, provider.RelayCredential, string, []byte, http.Header) (*http.Request, error)
	InspectRelayLimit(http.Header, []byte) manager.RelayLimitEvidence
	RelayStream(io.Writer, io.Reader) (string, error)
}

type State struct {
	Status         string `json:"status"`
	PID            int    `json:"pid,omitempty"`
	Clients        int    `json:"clients"`
	ActiveRequests int    `json:"active_requests"`
	Temporary      bool   `json:"temporary,omitempty"`
	Proxy          bool   `json:"proxy,omitempty"`
}

var (
	ErrBusy         = errors.New("relay has attached clients or active requests, close them before stopping")
	ErrStopped      = errors.New("start the relay with zai start relay first")
	errTemporary    = errors.New("close the temporary relay's Codex window before starting or attaching to a background relay")
	ErrProxyRunning = errors.New("the linked HTTP proxy is running, use zai status proxy")
	ErrRelayRunning = errors.New("the HTTPS relay is running, use zai status relay")
	ErrProxyLinked  = errors.New("unlink the Codex configuration with zai disable proxy before stopping the proxy")
	errControl      = errors.New("could not verify relay service, check the private control directory")
)

type worker struct {
	backend   Backend
	provider  Provider
	transport http.RoundTripper
	address   string
	temporary bool
	proxy     *proxyAdmission

	turns    sync.RWMutex // A chat switch may start only between upstream requests.
	mu       sync.Mutex
	sessions map[[32]byte]*commandSession
	probes   map[string]time.Time
	active   int
	stopping chan struct{}
}

func newWorker(backend Backend, provider Provider, transport http.RoundTripper, address string) *worker {
	return &worker{
		backend: backend, provider: provider, transport: transport, address: address,
		sessions: make(map[[32]byte]*commandSession), probes: make(map[string]time.Time), stopping: make(chan struct{}),
	}
}

func (s *worker) state() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := "running"
	if s.closed() {
		status = "stopping"
	}
	return State{Status: status, PID: os.Getpid(), Clients: len(s.sessions), ActiveRequests: s.active, Temporary: s.temporary, Proxy: s.proxy != nil}
}

// closed must be called with mu held to serialize admission with shutdown.
func (s *worker) closed() bool {
	select {
	case <-s.stopping:
		return true
	default:
		return false
	}
}

func (s *worker) stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.temporary || len(s.sessions) > 0 || s.active > 0 {
		return ErrBusy
	}
	if s.proxy != nil && s.proxy.linked != nil && s.proxy.linked() {
		return ErrProxyLinked
	}
	if !s.closed() {
		close(s.stopping)
	}
	return nil
}

// Only a digest of each random per-launch capability is kept in the worker.
func (s *worker) attach() (string, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		return "", nil, ErrStopped
	}
	token := rand.Text() + rand.Text()
	key := sha256.Sum256([]byte("Bearer " + token))
	attached, cancel := context.WithCancel(context.Background())
	s.sessions[key] = &commandSession{attached: attached}
	return token, func() {
		s.mu.Lock()
		delete(s.sessions, key)
		s.mu.Unlock()
		cancel()
	}, nil
}

func (s *worker) begin(authorization string) *commandSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[sha256.Sum256([]byte(authorization))]
	if session == nil || s.closed() {
		return nil
	}
	s.active++
	return session
}

func (s *worker) end() {
	s.mu.Lock()
	s.active--
	s.mu.Unlock()
}

// ChildCommand is gated by a private readiness pipe passed by Start.
const ChildCommand = "_relay"

type Service interface {
	Backend
	Root() string
	ResumeRelay(context.Context) error
	ResumeStandalone(context.Context, func() error) error
}

type LaunchFunc func(context.Context, string, string, string) error
