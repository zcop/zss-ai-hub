package manager

import (
	"context"
	"database/sql"
	"errors"

	"zss.local/zai/internal/manager/provider"
)

const (
	DaemonGraceful = "graceful"
	DaemonRestart  = "restart"
	DaemonIgnore   = "ignore"
)

var ErrDaemonMustStop = errors.New("daemon policy is ignore, stop the daemon before switching or choose another policy")

func ValidateDaemonPolicy(mode string) error {
	switch mode {
	case DaemonGraceful, DaemonRestart, DaemonIgnore:
		return nil
	default:
		return errors.New("daemon policy must be graceful, restart or ignore")
	}
}

func (m *Manager) pauseForActivation(ctx context.Context, tx *sql.Tx, adapter provider.Activation, home string, restart bool) (func() error, error) {
	policy, err := m.readPolicy(tx)
	if err != nil {
		return nil, err
	}
	if restart || policy.DaemonPolicy == DaemonRestart {
		p, ok := m.provider.(provider.ForcedSwitch)
		if !ok {
			return nil, errors.New("forced daemon restart is unsupported for this provider")
		}
		return p.PauseForForcedSwitch(ctx, home)
	}
	if policy.DaemonPolicy == DaemonIgnore {
		// Leave daemon lifecycle alone while protecting the working login
		// from a daemon that could still persist its own credentials.
		if err := adapter.CheckPaused(home); err != nil {
			return nil, errors.Join(ErrDaemonMustStop, err)
		}
		return func() error { return nil }, nil
	}
	return adapter.PauseForRenewal(ctx, home)
}
