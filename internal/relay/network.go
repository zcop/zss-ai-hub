package relay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"zss.local/zai/internal/diagnostics"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/proxy"
)

var errDeliveryUnknown = errors.New("connection restored with unconfirmed delivery")

// A reconnect never acquires a new grant. Even a dynamic proxy must stay
// pinned to the endpoint and revision that admitted this request.
type upstreamRequest struct {
	worker  *worker
	session *commandSession
	grant   manager.RelayGrant
	request *http.Request
}

func (u upstreamRequest) send(attempt *upstreamAttempt, cancel context.CancelFunc) (*http.Response, error) {
	req := u.request
	var budget recoveryBudget
	for {
		// The transport can retry a stale pooled connection internally.
		// Once any connection was handed over, assume the POST may have
		// reached the provider. An untraced transport gives no proof either.
		var acquiring, possiblySent atomic.Bool
		// A successful probe can still be followed by a stalled dial.
		// Apply the remaining budget only until the retry gets a socket.
		stopDialGuard := func() {}
		if !budget.deadline.IsZero() {
			timer := time.AfterFunc(time.Until(budget.deadline), cancel)
			stopDetach := context.AfterFunc(u.session.attached, cancel)
			stopDialGuard = func() {
				timer.Stop()
				stopDetach()
			}
		}
		trace := &httptrace.ClientTrace{
			GetConn: func(string) { acquiring.Store(true) },
			GotConn: func(httptrace.GotConnInfo) {
				possiblySent.Store(true)
				stopDialGuard()
			},
			WroteHeaders: func() { possiblySent.Store(true) },
			WroteRequest: func(httptrace.WroteRequestInfo) { possiblySent.Store(true) },
		}
		traced := req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
		// A monitor refresh during recovery predates the new send.
		attempt.started = time.Now().UTC()
		resp, err := u.worker.roundTrip(traced, u.grant)
		stopDialGuard()
		if err == nil || !proxy.ConnectionLost(err) {
			return resp, err
		}
		unsent := acquiring.Load() && !possiblySent.Load() && !errors.Is(err, proxy.ErrUpstreamUnavailable)
		stage := "awaiting_response"
		if unsent {
			stage = "connect"
		}
		if err := u.reconnect(&budget, stage, err); err != nil {
			return nil, err
		}
		if !unsent || req.Body != nil && req.GetBody == nil {
			return nil, errDeliveryUnknown
		}
		if req.Context().Err() != nil || u.session.attached.Err() != nil {
			return nil, context.Canceled
		}
		// Reopen only the filtered request body, with the same turn state.
		// The previous transport owns the old body even on a dial error.
		req = u.request.Clone(u.request.Context())
		if req.Body != nil {
			req.Body, err = req.GetBody()
			if err != nil {
				return nil, manager.ErrUsageDiscarded
			}
		}
		u.grant = u.grant.ForReconnect()
	}
}

// Keep waits and connectivity checks bounded independently of model
// generation. A successful reconnect must not shorten a long stream.
type recoveryBudget struct {
	deadline time.Time
	probes   int
}

func (u upstreamRequest) reconnect(b *recoveryBudget, stage string, failure error) error {
	delays := [...]time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second}
	if b.deadline.IsZero() {
		b.deadline = time.Now().Add(10 * time.Second)
	}
	ctx, cancel := context.WithDeadline(u.request.Context(), b.deadline)
	defer cancel()
	stop := context.AfterFunc(u.session.attached, cancel)
	defer stop()
	outcome := "exhausted"
	defer func() { diagnostics.RelayRecovery(stage, outcome, b.probes) }()

	for b.probes < len(delays) && ctx.Err() == nil && u.session.attached.Err() == nil {
		if delay := delays[b.probes]; delay > 0 {
			select {
			case <-ctx.Done():
				continue
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil || u.session.attached.Err() != nil {
			break
		}
		b.probes++
		check, done := context.WithTimeout(ctx, 3*time.Second)
		err := u.checkConnection(check)
		done()
		if u.request.Context().Err() != nil || u.session.attached.Err() != nil {
			break
		}
		if ctx.Err() != nil || !time.Now().Before(b.deadline) {
			break
		}
		if err == nil {
			outcome = "restored"
			return nil
		}
		if !proxy.ConnectionLost(err) {
			outcome = "route_changed"
			return err
		}
		// A probe timeout does not identify which hop was unavailable.
		if !errors.Is(err, context.DeadlineExceeded) {
			failure = err
		}
	}
	if u.request.Context().Err() != nil || u.session.attached.Err() != nil {
		outcome = "cancelled"
		return context.Canceled
	}
	if errors.Is(failure, proxy.ErrProxyNetwork) {
		if reporter, ok := u.worker.backend.(interface {
			ReportRelayProxyFailure(context.Context, manager.RelayGrant) error
		}); ok {
			report, done := context.WithTimeout(u.request.Context(), time.Second)
			defer done()
			_ = reporter.ReportRelayProxyFailure(report, u.grant)
		}
	}
	return failure
}

// Any HTTP response over verified TLS establishes reachability. Do not
// follow redirects, copy headers or send model input during a probe.
func (u upstreamRequest) checkConnection(ctx context.Context) error {
	probe, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://"+u.request.URL.Host+"/", nil)
	if err != nil {
		return manager.ErrUsageDiscarded
	}
	resp, err := u.worker.roundTrip(probe, u.grant.ForReconnect())
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
