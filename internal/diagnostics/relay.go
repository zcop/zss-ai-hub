package diagnostics

import (
	"log/slog"
	"math"
	"net/http"
	"time"

	"zss.local/zai/internal/manager"
)

// RelayRecovery records one recovery result without the underlying network
// error, endpoint, profile or request details.
func RelayRecovery(stage, outcome string, probes int) {
	if !validRelayRecovery(stage, outcome, probes) {
		return
	}
	entry := slog.NewRecord(time.Now().UTC(), slog.LevelInfo, "operation", 0)
	entry.Add("operation_id", operationID(), "component", "relay", "command", "network_recovery",
		"version", Version, "outcome", outcome, "stage", stage, "probes", probes)
	writeRecord(entry)
}

func validRelayRecovery(stage, outcome string, probes int) bool {
	switch stage {
	case "connect", "awaiting_response", "stream":
	default:
		return false
	}
	switch outcome {
	case "restored", "exhausted", "cancelled", "route_changed":
		return probes >= 0 && probes <= 4
	default:
		return false
	}
}

// A trace belongs to one forwarded request. Allocate its local operation ID
// only on a quota event, never from the client's or provider's request ID.
type QuotaTrace struct{ id string }

type QuotaDetails struct {
	Attempt            int    `json:"attempt"`
	HTTPStatus         int    `json:"http_status,omitempty"`
	Evidence           string `json:"evidence,omitempty"`
	TurnStateForwarded bool   `json:"turn_state_forwarded,omitempty"`
	manager.RelayLimitEvidence
}

func (t *QuotaTrace) Record(command, outcome string, details QuotaDetails) {
	if !details.valid(command, outcome) {
		return
	}
	if t.id == "" {
		t.id = operationID()
	}
	entry := slog.NewRecord(time.Now().UTC(), slog.LevelInfo, "operation", 0)
	entry.Add("operation_id", t.id, "component", "relay", "command", command,
		"version", Version, "outcome", outcome, "quota", details)
	writeRecord(entry)
}

// The writer and doctor use the same allowlist. Neither upstream fields
// nor strings from a locally edited log may appear verbatim in a report.
func (d QuotaDetails) valid(command, outcome string) bool {
	if d.Attempt < 1 || d.Attempt > 2 || !validHeader(d.Primary) || !validHeader(d.Secondary) {
		return false
	}
	switch d.Code {
	case "", "usage_limit_reached", "credits_depleted", "workspace_owner_usage_limit_reached",
		"workspace_member_usage_limit_reached", "workspace_owner_credits_depleted", "workspace_member_credits_depleted",
		"model_capacity_exceeded", "capacity_exceeded", "overloaded_error", "overloaded", "server_overloaded",
		"slow_down", "throttled", "throttling", "throttle", "rate_limit_reached", "rate_limit_exceeded":
	default:
		return false
	}
	switch command {
	case "upstream_429":
		if d.HTTPStatus != http.StatusTooManyRequests {
			return false
		}
		switch d.Evidence {
		case "backend_error_code", "backend_quota_headers", "model_capacity", "throttled", "unclassified", "ambiguous",
			"live_quota_exhausted", "usage_not_confirmed", "usage_check_pending", "usage_check_throttled":
		default:
			return false
		}
		switch outcome {
		case "retry_authorized", "no_replacement", "selection_changed", "selection_error",
			"policy_disabled", "retry_limit_reached", "disconnected", "passed_through":
			return true
		}
	case "retry_response":
		if d.Evidence != "" || d.Attempt != 2 {
			return false
		}
		switch outcome {
		case "received":
			return d.HTTPStatus >= 100 && d.HTTPStatus < 600
		case "network_error", "disconnected", "prepare_failed", "selection_changed":
			return d.HTTPStatus == 0
		}
	case "stream_quota_error":
		return d.Evidence == "" && outcome == "stream_started" && d.HTTPStatus >= 200 && d.HTTPStatus < 300
	}
	return false
}

func validHeader(h *manager.RelayQuotaHeader) bool {
	if h == nil {
		return true
	}
	for _, n := range []*float64{h.UsedPercent, h.WindowMinutes, h.ResetAfterSeconds} {
		if n != nil && (*n < 0 || math.IsInf(*n, 0) || math.IsNaN(*n)) {
			return false
		}
	}
	if h.ResetAt != nil {
		_, offset := h.ResetAt.Zone()
		if offset != 0 || h.ResetAt.Year() < 1 || h.ResetAt.Year() > 9999 {
			return false
		}
	}
	return h.UsedPercent == nil || *h.UsedPercent <= 100
}
