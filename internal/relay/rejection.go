package relay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"zss.local/zai/internal/manager"
)

const maxQuotaError = 256 << 10

// All rejection types share one retry before streaming.
func (s *worker) rejection(ctx context.Context, w http.ResponseWriter, session *commandSession, resp *http.Response, grant manager.RelayGrant, attempt upstreamAttempt) (manager.RelayGrant, bool) {
	code := resp.StatusCode
	if code < 400 || code > 599 {
		code = 502
	}
	retry := retryTime(resp.Header.Get("Retry-After"))
	var limit manager.RelayLimitEvidence
	if code == http.StatusTooManyRequests {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxQuotaError+1))
		if err == nil && len(raw) <= maxQuotaError {
			limit = s.provider.InspectRelayLimit(resp.Header, raw)
		}
	}
	resp.Body.Close()

	binding := grant.Binding()
	canRetry := attempt.number == 1 && (retry == nil || !retry.After(time.Now()))
	quota := false
	switch {
	case code == http.StatusTooManyRequests:
		next, confirmed := s.quotaDecision(ctx, session, binding, attempt, retry, limit)
		quota = confirmed
		if next.ProfileID != "" {
			return next, true
		}
	case code == http.StatusUnauthorized && canRetry:
		// Renewal coordinates its own health update on success.
		if next, ok := s.retryGrant(ctx, session, grant, code, attempt.started); ok {
			return next, true
		}
		s.report(binding, code, attempt.started, retry)
	default:
		// Report first, even on disconnect. A concurrent request may have
		// committed the same failover, making this observation stale.
		err := s.report(binding, code, attempt.started, retry)
		if canRetry && binding.AllowsGatewayRetry(resp.StatusCode) && (err == nil || errors.Is(err, manager.ErrUsageDiscarded)) {
			if next, ok := s.retryGrant(ctx, session, grant, resp.StatusCode, attempt.started); ok {
				return next, true
			}
		}
	}
	if retry != nil {
		w.Header().Set("Retry-After", retry.Format(http.TimeFormat))
	}
	// Upstream errors can contain login identifiers, prompts or credentials.
	// Keep those details out of the client response while distinguishing a
	// provider gateway timeout from an account rejection.
	message := rejectionMessage(code, quota, limit)
	reject(w, code, message)
	return manager.RelayGrant{}, false
}

// Only a renewed 401 may stay on the original profile and workspace.
// A gateway failure requires a verified switch to a different profile.
func (s *worker) retryGrant(ctx context.Context, session *commandSession, grant manager.RelayGrant, status int, started time.Time) (manager.RelayGrant, bool) {
	if ctx.Err() != nil || session.attached.Err() != nil {
		return manager.RelayGrant{}, false
	}
	check, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(session.attached, cancel)
	defer stop()

	var next manager.RelayGrant
	var err error
	if status == http.StatusUnauthorized {
		next, err = s.backend.RetryRelayAuth(check, grant, started)
	} else {
		next, err = s.backend.RetryRelayGateway(check, grant.Binding(), status, started)
	}
	if err != nil || check.Err() != nil || session.attached.Err() != nil ||
		next.ProfileID == "" || next.WorkspaceID == "" || next.AccessToken == "" || next.AccessToken == grant.AccessToken {
		return manager.RelayGrant{}, false
	}
	if next.ProfileID == grant.ProfileID && (status != http.StatusUnauthorized || next.WorkspaceID != grant.WorkspaceID) {
		return manager.RelayGrant{}, false
	}
	return next, true
}

func rejectionMessage(code int, quota bool, limit manager.RelayLimitEvidence) string {
	if quota {
		return "Quota exhausted. No automatic retry is available. Check standby profiles with //zai list or wait for reset."
	}
	if limit.Reason == manager.LimitOverloaded {
		return "The model is overloaded. Wait before retrying."
	}
	if limit.Reason == manager.LimitThrottled {
		return "The workspace is rate limited. Wait before retrying."
	}
	switch {
	case code == http.StatusTooManyRequests:
		return "HTTP 429. Check usage in ZAI before retrying."
	case code == http.StatusUnauthorized:
		return "The workspace rejected this login. Check the profile in ZAI or use Re-login."
	case code == http.StatusGatewayTimeout:
		return "The upstream model service timed out (HTTP 504). Retry the request. Check profile health in ZAI if it persists."
	case code >= 500 && code <= 599:
		return "The upstream model service is unavailable (HTTP " + strconv.Itoa(code) + "). Retry the request. Check profile health in ZAI if it persists."
	default:
		return "The selected workspace rejected the request. Check profile health in ZAI."
	}
}

func (s *worker) quotaDecision(ctx context.Context, session *commandSession, binding manager.RelayBinding, attempt upstreamAttempt, retry *time.Time, limit manager.RelayLimitEvidence) (manager.RelayGrant, bool) {
	var next manager.RelayGrant
	var err error
	d := attempt.details(http.StatusTooManyRequests)
	d.RelayLimitEvidence = limit
	binding = binding.WithLimit(limit)
	confirmed := limit.Kind == manager.RelayLimitExhausted
	d.Evidence = "unclassified"
	switch limit.Kind {
	case manager.RelayLimitExhausted:
		d.Evidence = "backend_error_code"
		if limit.ByHeader {
			d.Evidence = "backend_quota_headers"
		}
	case manager.RelayLimitCapacity:
		d.Evidence = "model_capacity"
		if limit.Reason == manager.LimitThrottled {
			d.Evidence = "throttled"
		}
	case manager.RelayLimitAmbiguous:
		d.Evidence = "ambiguous"
	}

	canRetry := attempt.number == 1 && ctx.Err() == nil && session.attached.Err() == nil
	switch {
	case confirmed && canRetry:
		// The manager records the rejection even if policy forbids retry.
		next, err = s.backend.RetryRelayQuota(ctx, binding, attempt.started, retry)
	case confirmed:
		report, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.backend.ReportRelayQuotaRejection(report, binding, attempt.started, retry)
	case limit.Kind == manager.RelayLimitAmbiguous && canRetry && binding.AllowsQuotaRetry():
		var result probeOutcome
		next, result = s.probeQuota(ctx, session, binding, attempt.started, retry)
		d.Evidence = string(result)
		confirmed = result == probeExhausted
		if !confirmed && result != probePending {
			s.report(binding, http.StatusTooManyRequests, attempt.started, retry)
		}
	default:
		s.report(binding, http.StatusTooManyRequests, attempt.started, retry)
	}

	if confirmed && err == nil && next.ProfileID != "" && next.ProfileID != binding.ID &&
		ctx.Err() == nil && session.attached.Err() == nil {
		attempt.trace.Record("upstream_429", "retry_authorized", d)
		return next, true
	}
	// Diagnostic labels only describe why nothing was retried. Never
	// return an unusable or stale grant for a decision that denied retry.
	outcome := "no_replacement"
	switch {
	case attempt.number > 1:
		outcome = "retry_limit_reached"
	case ctx.Err() != nil || session.attached.Err() != nil:
		outcome = "disconnected"
	case !binding.AllowsQuotaRetry() && (confirmed || limit.Kind == manager.RelayLimitAmbiguous):
		outcome = "policy_disabled"
	case !confirmed:
		outcome = "passed_through"
	case errors.Is(err, manager.ErrUsageDiscarded):
		outcome = "selection_changed"
	case err != nil && !errors.Is(err, manager.ErrProfileUnavailable):
		outcome = "selection_error"
	}
	attempt.trace.Record("upstream_429", outcome, d)
	return manager.RelayGrant{}, confirmed
}

func retryTime(value string) *time.Time {
	now := time.Now().UTC()
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		at := now.Add(time.Duration(seconds) * time.Second)
		return &at
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return &at
	}
	return nil
}
