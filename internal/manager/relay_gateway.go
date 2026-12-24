package manager

import (
	"context"
	"database/sql"
	"time"
)

// Keep the strictest failure threshold seen while admitting this request.
// Zero disables retries, even if automation is enabled later.
func (p SwitchPolicy) gatewayRetryThreshold(previous int, allowAuto bool) int {
	if !allowAuto || previous == 0 || p.FailureThreshold == 0 {
		return 0
	}
	return max(previous, p.FailureThreshold)
}

// RetryRelayGateway follows a switch already committed by ReportRelay.
// Concurrent failures may share that switch, but never rotate the pool again.
func (m *Manager) RetryRelayGateway(ctx context.Context, target RelayBinding, status int, started time.Time) (RelayGrant, error) {
	if !target.validRequestStart(started) || !target.AllowsGatewayRetry(status) {
		return RelayGrant{}, ErrUsageDiscarded
	}
	replacement, err := m.gatewayReplacement(ctx, target, status, started)
	if err != nil {
		return RelayGrant{}, err
	}
	return m.relayGrant(ctx, replacement)
}

func (m *Manager) gatewayReplacement(ctx context.Context, target RelayBinding, status int, started time.Time) (*relayRetry, error) {
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current, err := m.active(tx)
	if err != nil || current.ID == target.ID {
		return nil, ErrProfileUnavailable
	}
	policy, err := m.readPolicy(tx)
	threshold := policy.gatewayRetryThreshold(target.gatewayThreshold, err == nil && policy.Mode == "auto")
	if threshold == 0 {
		return nil, ErrUsageDiscarded
	}
	// Require the failure to be current at authorization. The scheduled
	// recheck can run while resolving the replacement workspace, so later
	// checks use the relay observation and switch history instead.
	previous, err := m.lookupID(tx, target.ID)
	now := time.Now()
	if err != nil || !previous.relayWaiting(now) ||
		previous.Live.ConsecutiveFailures < threshold ||
		previous.Live.RetryAt != nil && previous.Live.RetryAt.After(now) {
		return nil, ErrUsageDiscarded
	}
	requireProxy, err := m.retryNeedsProxy(ctx, tx, target, policy)
	if err != nil {
		return nil, err
	}
	return &relayRetry{
		original: target, started: started, status: status, id: current.ID,
		digest: current.digest, policy: policy, requireProxy: requireProxy,
	}, nil
}
