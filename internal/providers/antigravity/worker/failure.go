package worker

import (
	"fmt"
	"strings"

	"zss.local/zai/internal/providers/antigravity/failure"
)

// TurnError is a terminal failure. It can describe a partially executed
// turn, so even an apparently retryable cause never authorizes replay.
type TurnError struct {
	failure.Info
	Partial bool
}

func (e *TurnError) Unwrap() error { return ErrWorkerFailed }

func (e *TurnError) Error() string {
	var reason, advice string
	switch e.Health {
	case "auth_required":
		reason, advice = "Antigravity rejected the login", "Check profile health in ZAI."
	case "auth_check":
		reason, advice = "Antigravity sign-in failed or timed out", "Check profile health in ZAI."
	case "verification_required":
		reason, advice = "Google requires account verification", "Verify the account, then refresh it in ZAI."
	case "forbidden":
		reason, advice = "Antigravity denied access", "Check permissions for this model."
	case "model_error":
		reason, advice = "The selected Antigravity model is invalid or unavailable", "Check --model."
	case "request_error":
		reason = "Antigravity rejected the request"
	case "capacity":
		reason = "The Antigravity model is at capacity"
	case "rate_limited":
		reason = "Antigravity is limiting requests"
	case "unavailable":
		reason = "The Antigravity service is unavailable"
	case "network_error":
		reason = "The connection to Antigravity failed"
	case "timeout":
		reason = "The Antigravity turn timed out"
	default:
		return ErrWorkerFailed.Error()
	}
	if e.HTTPStatus != 0 {
		reason += fmt.Sprintf(" (HTTP %d)", e.HTTPStatus)
	}
	reason += "."
	if advice != "" {
		reason += " " + advice
	}
	if e.Partial {
		reason += " The turn timed out and may be incomplete."
	}
	return reason + " Review any tool effects before continuing."
}

func terminalFailure(message string, startup bool) error {
	if !startup && quotaRejection(message) {
		return ErrQuotaRejected
	}
	info := failure.Parse(message)
	if strings.TrimSpace(message) == "authentication failed or timed out" {
		info.Health = "auth_check"
	}
	if info.Health == "" || startup && info.Health != "auth_check" && info.Health != "model_error" && info.Health != "auth_required" {
		return ErrWorkerFailed
	}
	return &TurnError{Info: info}
}

// stderr can arrive on either side of the result and has no conversation
// ID. It may add a matching code or a timeout, never replace the cause.
func (e *TurnError) supplement(d failure.Info) {
	if d.Health == "timeout" && e.Health != "timeout" {
		e.Partial = true
	}
	if d.Health == e.Health && e.HTTPStatus == 0 {
		e.HTTPStatus = d.HTTPStatus
	}
}
