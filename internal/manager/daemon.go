package manager

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// WorkingDaemon inspects the shared home independently of the relay's selection.
func (m *Manager) WorkingDaemon(ctx context.Context) (string, error) {
	status, err := ReadDaemon(ctx, m.root, m.provider, "", false)
	return status.Status, err
}

// WorkingDaemonDetails requests the provider's local thread counts only when
// a user opens service status. Routine dashboard redraws skip this probe.
func (m *Manager) WorkingDaemonDetails(ctx context.Context) (DaemonStatus, error) {
	return ReadDaemon(ctx, m.root, m.provider, "", true)
}

// ReadDaemon defaults to the native working home, even when the relay has
// selected another profile or there is no catalog yet.
func ReadDaemon(ctx context.Context, root string, adapter Provider, name string, includeThreads bool) (DaemonStatus, error) {
	var home string
	if name != "" {
		r, err := readRuntimeRecord(ctx, root, adapter, name)
		if err != nil {
			return DaemonStatus{}, err
		}
		home = r.home
	} else {
		if _, ok := adapter.(provider.DaemonState); !ok {
			return DaemonStatus{Status: "unsupported"}, nil
		}
		var err error
		home, err = ReadWorkingHome(root, adapter)
		if err != nil {
			return DaemonStatus{}, errors.New("cannot locate the working home")
		}
		home, err = filepath.EvalSymlinks(home)
		if err != nil {
			return DaemonStatus{Status: "unknown"}, ctx.Err()
		}
	}
	if !includeThreads {
		return DaemonStatus{Status: daemonState(ctx, adapter, home)}, ctx.Err()
	}
	p, ok := adapter.(provider.DaemonThreads)
	if !ok {
		return DaemonStatus{Status: "unsupported"}, nil
	}
	return p.DaemonThreads(ctx, home), ctx.Err()
}

// ControlDaemon serializes lifecycle changes with usage job admission,
// re-login and switching. Keep the writer lock through a bounded restart,
// even if the caller cancels after shutdown has already begun.
func (m *Manager) ControlDaemon(ctx context.Context, action, name string) (string, error) {
	return m.controlDaemon(ctx, action, name, false)
}

func (m *Manager) ForceControlDaemon(ctx context.Context, action, name string) (string, error) {
	if action != "stop" && action != "restart" {
		return "", errors.New("force is only available for daemon stop or restart")
	}
	return m.controlDaemon(ctx, action, name, true)
}

func (m *Manager) controlDaemon(ctx context.Context, action, ref string, force bool) (string, error) {
	if action != "start" && action != "stop" && action != "restart" {
		return "", errors.New("invalid daemon action")
	}
	name, id, err := splitProfileRef(ref)
	if err != nil {
		return "", err
	}
	adapter, ok := m.provider.(provider.DaemonController)
	if !ok {
		return "unsupported", errors.New("daemon control is unsupported for this provider or platform")
	}
	control := adapter.ControlDaemon
	if force {
		p, ok := m.provider.(provider.ForcedDaemonController)
		if !ok {
			return "unsupported", errors.New("forced daemon control is unsupported for this provider or platform")
		}
		control = p.ForceControlDaemon
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	tx, err := m.db.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return "", err
	}

	var home string
	var owner record
	if ref != "" && action == "stop" {
		// An externally started standby daemon can be inspected and stopped.
		if id != "" {
			owner, err = m.lookupID(tx, id)
		} else {
			owner, err = m.lookup(tx, name)
		}
		home = owner.home
	} else {
		home, err = m.resolveWorkingHome(tx, false)
		if err != nil {
			return "", errors.New("cannot verify the existing working home, check the configured path")
		}
		owner, err = m.workingOwner(tx, home)
	}
	if err != nil {
		return "", err
	}
	if name != "" && owner.Name != name || id != "" && owner.ID != id {
		return "", errors.New("start or restart requires the profile in the working home")
	}
	if owner.busy(time.Now()) {
		return "", ErrProfileBusy
	}
	if owner.ID != "" {
		if owner.home != home || (action == "stop" && m.checkHome(owner) != nil) {
			return "", errors.New("cannot verify the profile home")
		}
		if action != "stop" {
			if err := m.allowNativeNetwork(ctx, tx, owner.ID); err != nil {
				return "", err
			}
			if owner.RemovedAt != nil {
				return "", ErrProfileUnavailable
			}
			if err := owner.canLaunch(); err != nil {
				return "", err
			}
			checkErr := m.observe(&owner)
			if err := owner.saveObservation(tx); err != nil {
				return "", err
			}
			if checkErr != nil {
				return "", errors.Join(errors.New("cannot verify the working profile, check its login"), tx.Commit())
			}
		}
	}
	// A changed login invalidates cached usage even if the native command fails.
	state, err := control(ctx, home, action)
	return state, errors.Join(err, tx.Commit())
}
