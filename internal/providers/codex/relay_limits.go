package codex

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// Only machine fields establish exhausted quota. In particular, a throttled
// request can produce the same HTTP status while both windows have room.
type relayFailure struct {
	Code, Type, Message string
}

func (f relayFailure) quota() bool {
	for _, value := range []string{f.Code, f.Type} {
		switch value {
		case "usage_limit_reached", "credits_depleted",
			"workspace_owner_usage_limit_reached", "workspace_member_usage_limit_reached",
			"workspace_owner_credits_depleted", "workspace_member_credits_depleted":
			return true
		}
	}
	return false
}

func (f relayFailure) transient() bool {
	return f.transientReason() != ""
}

func (f relayFailure) transientReason() provider.LimitReason {
	for _, value := range []string{f.Code, f.Type} {
		switch value {
		case "model_capacity_exceeded", "capacity_exceeded", "overloaded_error", "overloaded",
			"server_overloaded":
			return provider.LimitOverloaded
		case "slow_down", "throttled", "throttling", "throttle":
			return provider.LimitThrottled
		}
	}
	// Some gateways return only a text capacity error. This can rule out
	// a quota switch but never trigger one.
	message := strings.ToLower(f.Message)
	switch {
	case strings.Contains(message, "at capacity"), strings.Contains(message, "overloaded"):
		return provider.LimitOverloaded
	case strings.Contains(message, "throttl"):
		return provider.LimitThrottled
	}
	return ""
}

func (a Adapter) ClassifyRelayLimit(headers http.Header, body []byte) provider.RelayLimitKind {
	return a.InspectRelayLimit(headers, body).Kind
}

// InspectRelayLimit classifies a bounded rejection. With a nil body it
// extracts only the measurements needed to diagnose a retry response.
func (Adapter) InspectRelayLimit(headers http.Header, body []byte) provider.RelayLimitEvidence {
	now := time.Now().UTC()
	primary, primaryFull := relayQuotaHeader(headers, "X-Codex-Primary", now)
	secondary, secondaryFull := relayQuotaHeader(headers, "X-Codex-Secondary", now)
	result := provider.RelayLimitEvidence{Kind: provider.RelayLimitAmbiguous, Primary: primary, Secondary: secondary}
	var reply struct{ Error *relayFailure }
	var message string
	if len(body) != 0 && json.Unmarshal(body, &reply) == nil && reply.Error != nil {
		// Keep only recognized machine codes. Messages can veto retry, but
		// never leave the adapter, even when a message mentions quota.
		for _, code := range []string{reply.Error.Code, reply.Error.Type} {
			failure := relayFailure{Code: code}
			if reason := failure.transientReason(); reason != "" {
				result.Code, result.Kind, result.Reason = code, provider.RelayLimitCapacity, reason
				return result
			}
			switch {
			case failure.quota():
				result.Code, result.Kind = code, provider.RelayLimitExhausted
			case result.Code == "" && (code == "rate_limit_reached" || code == "rate_limit_exceeded"):
				result.Code = code
			}
		}
		message = reply.Error.Message
	} else {
		message = string(body)
	}
	if reason := (relayFailure{Message: message}).transientReason(); reason != "" {
		result.Kind, result.Reason = provider.RelayLimitCapacity, reason
		return result
	}
	if result.Kind != provider.RelayLimitExhausted && (primaryFull || secondaryFull) {
		result.Kind, result.ByHeader = provider.RelayLimitExhausted, true
	}
	if primaryFull {
		recordRelayWindow(&result, primary, now)
	}
	if secondaryFull {
		recordRelayWindow(&result, secondary, now)
	}
	return result
}

// Only a full window with a known duration explains a particular quota
// limit. Weekly depletion takes precedence in either header position.
func recordRelayWindow(result *provider.RelayLimitEvidence, window *provider.RelayQuotaHeader, now time.Time) {
	if window.WindowMinutes == nil || result.Reason == provider.LimitWeekly {
		return
	}
	switch *window.WindowMinutes {
	case 5 * 60:
		result.Reason = provider.LimitShort
	case 7 * 24 * 60:
		result.Reason = provider.LimitWeekly
	default:
		return
	}
	result.ResetAt = window.ResetAt
	if result.ResetAt == nil && window.ResetAfterSeconds != nil {
		result.ResetAt = utcTime(now.Add(time.Duration(*window.ResetAfterSeconds * float64(time.Second))))
	}
}

func relayMeasurement(values []string) *float64 {
	if len(values) != 1 {
		return nil
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(values[0]), 64)
	if err != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func relayResetAt(values []string) *time.Time {
	if len(values) != 1 {
		return nil
	}
	if epoch := relayMeasurement(values); epoch != nil {
		if *epoch >= 10_000_000_000 {
			*epoch /= 1000 // milliseconds
		}
		if *epoch >= 253402300800 { // year 10000
			return nil
		}
		sec, frac := math.Modf(*epoch)
		reset := time.Unix(int64(sec), int64(frac*1e9)).UTC()
		return &reset
	}
	reset, err := time.Parse(time.RFC3339, strings.TrimSpace(values[0]))
	if err != nil || reset.UTC().Year() < 1 || reset.UTC().Year() > 9999 {
		return nil
	}
	reset = reset.UTC()
	return &reset
}

func relayQuotaHeader(headers http.Header, prefix string, now time.Time) (*provider.RelayQuotaHeader, bool) {
	relative := headers.Values(prefix + "-Reset-After-Seconds")
	absolute := headers.Values(prefix + "-Reset-At")
	window := provider.RelayQuotaHeader{
		UsedPercent:       relayMeasurement(headers.Values(prefix + "-Used-Percent")),
		WindowMinutes:     relayMeasurement(headers.Values(prefix + "-Window-Minutes")),
		ResetAfterSeconds: relayMeasurement(relative),
		ResetAt:           relayResetAt(absolute),
	}
	if window.UsedPercent != nil && *window.UsedPercent > 100 {
		window.UsedPercent = nil
	}
	if window == (provider.RelayQuotaHeader{}) {
		return nil, false
	}
	// A duplicate, expired or invalid reset must never authorize a switch.
	after := window.ResetAfterSeconds
	const maxSeconds = float64(math.MaxInt64 / int64(time.Second))
	full := window.UsedPercent != nil && *window.UsedPercent == 100 &&
		(len(relative) == 0 || after != nil && *after >= 1e-9 && *after <= maxSeconds) &&
		(len(absolute) == 0 || window.ResetAt != nil && window.ResetAt.After(now))
	return &window, full
}
