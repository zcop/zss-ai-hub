package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"zss.local/zai/internal/diagnostics"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/proxy"
)

const maxBody = 64 << 20

func reject(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
}

func (s *worker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.proxy != nil {
		s.serveProxy(w, r)
		return
	}
	var session *commandSession
	if r.Host == s.address && len(r.Header.Values("Authorization")) == 1 {
		session = s.begin(r.Header.Get("Authorization"))
	}
	if session == nil {
		reject(w, 401, "Invalid or detached relay session.")
		return
	}
	defer s.end()
	if r.Method != http.MethodPost || r.RequestURI != r.URL.Path ||
		(r.URL.Path != "/v1/responses" && r.URL.Path != "/v1/responses/compact") {
		reject(w, 404, "Unknown Responses endpoint.")
		return
	}
	raw, ok := readRequest(w, r)
	if !ok {
		return
	}
	if !json.Valid(raw) {
		reject(w, 400, "Invalid Responses request.")
		return
	}
	// Filter local exchanges on every replay, including compaction. A local
	// turn needs no model grant and never contributes a model health result.
	raw, command, local, err := s.provider.RelayInput(raw, r.URL.Path == "/v1/responses/compact", r.Header)
	if err != nil {
		reject(w, 400, "Invalid Responses input.")
		return
	}
	if local {
		// A launcher may have detached while the body was arriving. An
		// admitted stream can finish, but local controls need a live client.
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		stop := context.AfterFunc(session.attached, cancel)
		defer stop()
		if session.attached.Err() != nil {
			reject(w, 401, "Invalid or detached relay session.")
			return
		}
		answer := s.command(ctx, session, command)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(s.provider.RelayReply(answer))
		return
	}
	s.forward(w, r, session, r.URL.Path == "/v1/responses", func(ctx context.Context, grant manager.RelayGrant) (*http.Request, error) {
		return s.provider.RelayRequest(ctx, grant.RelayCredential, r.URL.Path, raw, r.Header)
	})
}

// An upstream attempt has its own observation time. Only quota diagnostics
// share an operation ID with an earlier attempt on the same request.
type upstreamAttempt struct {
	number    int
	started   time.Time
	turnState bool
	trace     *diagnostics.QuotaTrace
}

func (a upstreamAttempt) details(status int) diagnostics.QuotaDetails {
	return diagnostics.QuotaDetails{Attempt: a.number, HTTPStatus: status, TurnStateForwarded: a.turnState}
}

func (s *worker) forward(w http.ResponseWriter, r *http.Request, session *commandSession, stream bool, build func(context.Context, manager.RelayGrant) (*http.Request, error)) {
	// Keep interactive switches out of the entire request, including the
	// single retry the manager may authorize before any output is sent.
	s.turns.RLock()
	defer s.turns.RUnlock()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	grant, err := s.backend.RelayGrant(ctx)
	if err != nil || grant.ProfileID == "" {
		if errors.Is(err, proxy.ErrUpstreamUnavailable) {
			reject(w, 502, "Connection failed during workspace lookup. The model request was not sent. Try again.")
			return
		}
		if rejectProxyError(w, err) {
			return
		}
		reject(w, 503, "Cannot verify the active profile. Check its login and workspace.")
		return
	}
	turnHeader := s.turnStateHeader()
	initialRoute := routeForTurn(grant)
	turn := session.states.lookup(turnValue(r.Header, turnHeader), initialRoute)
	var retryStatus int
	var trace diagnostics.QuotaTrace
	for number := 1; number <= 2; number++ {
		attempt := upstreamAttempt{number: number, trace: &trace}
		retryingQuota := retryStatus == http.StatusTooManyRequests
		// Rebuild from filtered input. No credentials or response headers
		// from the rejected workspace may accompany the replacement grant.
		req, err := build(ctx, grant)
		if err != nil {
			if retryingQuota {
				trace.Record("retry_response", "prepare_failed", attempt.details(0))
			}
			reject(w, 400, "Cannot prepare Responses request.")
			return
		}
		// A renewed login may use the same route. A failover never inherits
		// an earlier workspace's routing token.
		if turn != "" && routeForTurn(grant) == initialRoute {
			req.Header.Set(turnHeader, turn)
			attempt.turnState = true
		}
		// Rebuilding a large input can outlast the client attachment.
		if number > 1 && (ctx.Err() != nil || session.attached.Err() != nil) {
			if req.Body != nil {
				req.Body.Close()
			}
			if retryingQuota {
				trace.Record("retry_response", "disconnected", attempt.details(0))
			}
			reject(w, retryStatus, "The client disconnected before retry.")
			return
		}
		upstream := upstreamRequest{worker: s, session: session, grant: grant, request: req}
		response, err := upstream.send(&attempt, cancel)
		if err != nil {
			if errors.Is(err, manager.ErrUsageDiscarded) {
				if retryingQuota {
					trace.Record("retry_response", "selection_changed", attempt.details(0))
				}
				reject(w, 503, "The selected profile or login changed. Check progress before continuing.")
				return
			}
			if retryingQuota {
				trace.Record("retry_response", "network_error", attempt.details(0))
			}
			if rejectProxyError(w, err) {
				return
			}
			if errors.Is(err, errDeliveryUnknown) {
				reject(w, 502, "Connection restored. The last request may have reached the server. Check progress before continuing.")
				return
			}
			// This local 502 carries no provider rejection. Recovery records
			// the network outcome separately from the profile's health.
			reject(w, 502, "The connection to the selected workspace failed. Check progress before continuing.")
			return
		}
		// A second 429 has its own terminal decision on this same trace.
		if retryingQuota && response.StatusCode != http.StatusTooManyRequests {
			details := attempt.details(response.StatusCode)
			details.RelayLimitEvidence = s.provider.InspectRelayLimit(response.Header, nil)
			trace.Record("retry_response", "received", details)
		}
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			if value := turnValue(response.Header, turnHeader); value != "" {
				session.states.remember(value, routeForTurn(grant))
				w.Header().Set(turnHeader, value)
			}
			s.deliver(w, r, response, upstream, attempt, stream)
			return
		}
		next, ok := s.rejection(ctx, w, session, response, grant, attempt)
		if !ok {
			return
		}
		grant = next
		retryStatus = response.StatusCode
	}
}

func rejectProxyError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, proxy.ErrProxyUnavailable), errors.Is(err, proxy.ErrInvalidConfig), errors.Is(err, proxy.ErrInvalidRoute):
		reject(w, 502, "The selected profile's outbound proxy is unavailable.")
	case errors.Is(err, proxy.ErrProxyBusy):
		reject(w, 503, "The selected outbound proxy has reached its concurrent request limit.")
	default:
		return false
	}
	return true
}

func (s *worker) roundTrip(req *http.Request, grant manager.RelayGrant) (*http.Response, error) {
	if grant.RequiresOutboundProxy() {
		routed, ok := s.backend.(interface {
			RoundTripRelayProxy(*http.Request, manager.RelayGrant) (*http.Response, error)
		})
		if !ok {
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, proxy.ErrProxyUnavailable
		}
		return routed.RoundTripRelayProxy(req, grant)
	}
	if check, ok := s.backend.(interface {
		ValidateRelayDirect(context.Context, manager.RelayGrant) error
	}); ok {
		if err := check.ValidateRelayDirect(req.Context(), grant); err != nil {
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, err
		}
	}
	return s.transport.RoundTrip(req)
}

// Once a stream has started a second attempt could duplicate model output
// or tool calls. Even an application error inside HTTP 200 is terminal.
func (s *worker) deliver(w http.ResponseWriter, r *http.Request, response *http.Response, upstream upstreamRequest, attempt upstreamAttempt, stream bool) {
	binding := upstream.grant.Binding()
	for _, name := range []string{"Content-Type", "X-Request-Id", "OpenAI-Model", "X-Models-Etag", "X-Reasoning-Included"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	client := &flushWriter{dst: w}
	health, err := s.copyResponse(client, response.Body, stream)
	if health != "" {
		if health == manager.RelayQuotaExhausted {
			details := attempt.details(response.StatusCode)
			details.RelayLimitEvidence = s.provider.InspectRelayLimit(response.Header, nil)
			attempt.trace.Record("stream_quota_error", "stream_started", details)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.backend.ReportRelayStreamFailure(ctx, binding, health, attempt.started, retryTime(response.Header.Get("Retry-After")))
	}
	if err != nil {
		if health == "" && !client.failed && r.Context().Err() == nil && upstream.session.attached.Err() == nil {
			// A recovered connection can serve the next turn, but cannot
			// resume a partial stream.
			_ = upstream.reconnect(&recoveryBudget{}, "stream", err)
		}
		// Do not turn a truncated stream into a successful response.
		panic(http.ErrAbortHandler)
	}
	if health == "" {
		s.report(binding, response.StatusCode, attempt.started, nil)
	}
}

// Close the response and release its proxy slot before a recovery probe.
func (s *worker) copyResponse(dst io.Writer, body io.ReadCloser, stream bool) (string, error) {
	defer body.Close()
	if stream {
		return s.provider.RelayStream(dst, body)
	}
	_, err := io.Copy(dst, body)
	return "", err
}

func (s *worker) report(binding manager.RelayBinding, status int, started time.Time, retry *time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.backend.ReportRelay(ctx, binding, status, started, retry)
}

// A downstream write can fail before the server cancels the request.
// That failure provides no evidence about the upstream profile.
type flushWriter struct {
	dst    http.ResponseWriter
	failed bool
}

func (w *flushWriter) Write(b []byte) (int, error) {
	n, err := w.dst.Write(b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = http.NewResponseController(w.dst).Flush()
	}
	w.failed = err != nil
	return n, err
}
