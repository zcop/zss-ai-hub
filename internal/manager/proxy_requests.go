package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

var errProxyNeedsRelay = errors.New("this profile requires an outbound proxy, start the HTTPS relay before selecting it")
var errProxyNativeOperation = errors.New("this action uses native client networking and is unavailable while the profile requires an outbound proxy")

func proxyRequestFailed(err error) bool {
	return errors.Is(err, proxy.ErrProxyUnavailable) || errors.Is(err, proxy.ErrProxyBusy) || errors.Is(err, proxy.ErrUpstreamUnavailable) ||
		errors.Is(err, proxy.ErrInvalidConfig) || errors.Is(err, proxy.ErrInvalidRoute) || errors.Is(err, errProxyNativeOperation)
}

func (m *Manager) proxyFallbackAllowed(ctx context.Context, q rowQuerier) (bool, error) {
	policy, err := m.readPolicy(q)
	return err == nil && policy.ProxyFallback == ProxyFallbackDirect, err
}

func (m *Manager) allowNativeNetwork(ctx context.Context, q rowQuerier, id string) error {
	required, err := m.requiredProxy(ctx, q, id)
	if err == nil && required {
		return errProxyNativeOperation
	}
	return err
}

// This only controls whether the outgoing profile restricts the choice of
// standby. A replacement always has to satisfy its own route assignment.
func (m *Manager) standbyNeedsProxy(ctx context.Context, q rowQuerier, source string, policy SwitchPolicy) (bool, error) {
	if source == "" || policy.ProxyFailover == ProxyFailoverProfile {
		return false, nil
	}
	return m.requiredProxy(ctx, q, source)
}

// A retry must honor both the route at admission and the current assignment.
func (m *Manager) retryNeedsProxy(ctx context.Context, q rowQuerier, target RelayBinding, policy SwitchPolicy) (bool, error) {
	if target.standbyNeedsProxy(policy) {
		return true, nil
	}
	return m.standbyNeedsProxy(ctx, q, target.ID, policy)
}

func (m *Manager) proxyStandbyEligible(ctx context.Context, q rowQuerier, id string, relay, requireProxy bool) (bool, error) {
	assigned, err := m.requiredProxy(ctx, q, id)
	if err != nil || !assigned {
		return !requireProxy, err
	}
	if !relay {
		return false, nil
	}
	return m.proxyReady(ctx, q, id)
}

// Bind the transport to the profile and endpoint chosen at admission.
// Network failures never return an HTTP status that quota policy can use.
type profileTransport struct {
	manager *Manager
	route   proxy.Route
}

func (t profileTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.send(req, false)
}

func (t profileTransport) send(req *http.Request, recoverConnection bool) (*http.Response, error) {
	if t.manager.outbound == nil || t.route.Proxy == nil && !t.route.DirectFallback {
		closeProxyRequest(req)
		return nil, proxy.ErrProxyUnavailable
	}
	current, err := t.manager.proxyRouteCurrent(req.Context(), t.manager.db, t.route)
	if err != nil || !current {
		closeProxyRequest(req)
		return nil, proxy.ErrProxyUnavailable
	}
	resp, err := t.manager.outbound.RoundTrip(req, t.route)
	// Model traffic gets a chance to reconnect through this exact proxy
	// before its cooldown starts. Explicit handshake rejections are final.
	if recoverConnection && errors.Is(err, proxy.ErrProxyNetwork) {
		return nil, err
	}
	if errors.Is(err, proxy.ErrProxyUnavailable) && req.Context().Err() == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = t.manager.ReportProxyFailure(ctx, t.route)
	}
	return resp, err
}

func (m *Manager) routedUsage(ctx context.Context, raw []byte, route proxy.Route) (UsageResult, error) {
	adapter, ok := m.provider.(provider.RoutedUsage)
	if !ok {
		return UsageResult{Health: "proxy_error"}, errProxyNativeOperation
	}
	return adapter.CheckRoutedUsage(ctx, raw, profileTransport{m, route})
}

func (m *Manager) relayCredential(ctx context.Context, adapter provider.Relay, r record, raw []byte, route proxy.Route) (provider.RelayCredential, error) {
	if route.Proxy == nil {
		return adapter.RelayCredential(ctx, r.home, raw)
	}
	routed, ok := adapter.(provider.RoutedRelay)
	if !ok {
		return provider.RelayCredential{}, errProxyNativeOperation
	}
	return routed.RoutedRelayCredential(ctx, r.home, raw, profileTransport{m, route})
}

func (g RelayGrant) RequiresOutboundProxy() bool { return g.egress.Proxy != nil }

// RoundTripRelayProxy uses the exact route in the verified grant. The
// worker has no option to substitute its usual direct transport.
func (m *Manager) RoundTripRelayProxy(req *http.Request, grant RelayGrant) (*http.Response, error) {
	if grant.ProfileID == "" || grant.egress.ProfileID != grant.ProfileID || grant.egress.Proxy == nil {
		closeProxyRequest(req)
		return nil, proxy.ErrProxyUnavailable
	}
	if err := m.validateRetrySend(req.Context(), grant); err != nil {
		closeProxyRequest(req)
		return nil, err
	}
	return (profileTransport{m, grant.egress}).send(req, true)
}

// ReportRelayProxyFailure applies the cooldown only to the original revision.
func (m *Manager) ReportRelayProxyFailure(ctx context.Context, grant RelayGrant) error {
	return m.ReportProxyFailure(ctx, grant.egress)
}

func closeProxyRequest(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

func (m *Manager) validateDirectRetry(ctx context.Context, q rowQuerier, retry *relayRetry) error {
	policy, err := m.readPolicy(q)
	if err != nil || policy != retry.policy || retry.requireProxy {
		return proxy.ErrProxyUnavailable
	}
	if required, err := m.retryNeedsProxy(ctx, q, retry.original, policy); err != nil || required {
		return proxy.ErrProxyUnavailable
	}
	return nil
}

// Rebuilding a large request can outlast its selection, login or policy.
// Refuse to send a retry after a switch or a change to either credential.
func (m *Manager) validateRetrySend(ctx context.Context, grant RelayGrant) error {
	if grant.retry == nil && !grant.revalidate {
		return nil
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ErrUsageDiscarded
	}
	defer tx.Rollback()
	if grant.retry != nil && grant.egress.Proxy == nil {
		if err := m.validateDirectRetry(ctx, tx, grant.retry); err != nil {
			return err
		}
	}
	current, activation, err := m.relaySelection(tx, grant.retry)
	if err != nil || activation != grant.activation || current.ID != grant.ProfileID ||
		!hmac.Equal(current.digest, grant.digest) || grant.revalidate && (!m.relayActive() || !current.relayLoginValid(m.provider, time.Now())) {
		return ErrUsageDiscarded
	}
	if _, err := m.validatedSnapshot(current); err != nil {
		return ErrUsageDiscarded
	}
	return nil
}

func (m *Manager) ValidateRelayDirect(ctx context.Context, grant RelayGrant) error {
	if grant.ProfileID == "" || grant.egress.ProfileID != grant.ProfileID || grant.egress.Proxy != nil {
		return proxy.ErrProxyUnavailable
	}
	if err := m.validateRetrySend(ctx, grant); err != nil {
		return err
	}
	current, err := m.proxyRouteCurrent(ctx, m.db, grant.egress)
	if err != nil || !current {
		return proxy.ErrProxyUnavailable
	}
	return nil
}

// CheckNativeRoute protects the Bash wrapper's native launch without requiring
// it to migrate an older or absent catalog. Account-agnostic client commands
// remain outside ZAI's managed network scope.
func (m *Manager) CheckNativeRoute(ctx context.Context) error {
	if m.db == nil {
		return nil
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if configured, err := proxySchemaAvailable(ctx, tx); err != nil || !configured {
		return err
	}
	home, err := m.configuredHome(tx)
	if err != nil {
		return err
	}
	var required bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM profile_proxy_assignments AS a JOIN profiles AS p ON p.id=a.profile_id
		WHERE p.provider=? AND p.removed_at IS NULL AND (
		  p.home_path=? OR p.id=(SELECT profile_id FROM working_homes WHERE provider=?) OR
		  p.id=(SELECT profile_id FROM active_profiles WHERE provider=?)
		))`, m.provider.ID(), home, m.provider.ID(), m.provider.ID()).Scan(&required)
	if err == nil && required {
		return errProxyNeedsRelay
	}
	return err
}

// Network route is part of server-issued turn-state ownership.
func (g RelayGrant) OutboundProxyIdentity() (string, int64) {
	if g.egress.Proxy == nil {
		return "", 0
	}
	return g.egress.Proxy.ID, g.egress.Proxy.Revision
}

func (g RelayGrant) OutboundProxyFallback() bool { return g.egress.DirectFallback }
