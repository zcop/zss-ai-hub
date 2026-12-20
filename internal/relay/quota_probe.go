package relay

import (
	"context"
	"time"

	"zss.local/zai/internal/manager"
)

const quotaProbeInterval = 30 * time.Second

type probeOutcome string

const (
	probePending     probeOutcome = "usage_check_pending"
	probeThrottled   probeOutcome = "usage_check_throttled"
	probeExhausted   probeOutcome = "live_quota_exhausted"
	probeUnconfirmed probeOutcome = "usage_not_confirmed"
)

func (s *worker) probeQuota(ctx context.Context, session *commandSession, binding manager.RelayBinding, started time.Time, retry *time.Time) (manager.RelayGrant, probeOutcome) {
	s.mu.Lock()
	now := time.Now()
	for id, until := range s.probes {
		if !until.IsZero() && !until.After(now) {
			delete(s.probes, id)
		}
	}
	if until, exists := s.probes[binding.ID]; exists {
		s.mu.Unlock()
		// A concurrent rejection should neither replay this request nor
		// overwrite the observation while its quota probe is in progress.
		if until.IsZero() {
			return manager.RelayGrant{}, probePending
		}
		return manager.RelayGrant{}, probeThrottled
	}
	s.probes[binding.ID] = time.Time{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.probes[binding.ID] = time.Now().Add(quotaProbeInterval)
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(session.attached, cancel)
	defer stop()
	grant, confirmed := s.backend.ProbeRelayQuota(ctx, binding, started, retry)
	if confirmed {
		return grant, probeExhausted
	}
	return grant, probeUnconfirmed
}
