package manager

import (
	"context"
	"time"
)

// The HTTP transport can succeed even when a Responses stream fails.
// Keep the application failure without inventing an upstream HTTP error.
func (m *Manager) ReportRelayStreamFailure(ctx context.Context, target RelayBinding, health string, started time.Time, retry *time.Time) error {
	switch health {
	case "rate_limited", RelayQuotaExhausted, "error":
	default:
		return ErrUsageDiscarded
	}
	if len(target.digest) == 0 || started.IsZero() {
		return ErrUsageDiscarded
	}
	return m.recordRelay(ctx, target, UsageResult{Health: health, RetryAt: retry}, started)
}
