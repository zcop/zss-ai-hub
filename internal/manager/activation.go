package manager

import (
	"bytes"
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"zss.local/zai/internal/manager/provider"
)

type activationOptions struct {
	requireReady  bool
	relayOnly     bool
	restartDaemon bool
	explicitNext  bool
	automatic     bool
	reapply       bool
	route         *familyRoute
	source        *record
}

// Workers and the HTTPS relay use the selected profile directly. A
// standalone shared-home client also needs an installed working login.
func (m *Manager) hasActivation(current record, relay bool) bool {
	_, worker := m.provider.(provider.Worker)
	return current.ID != "" && (worker || relay || current.storage != nil)
}

func (opts activationOptions) checkReady(target record) error {
	now := time.Now()
	if opts.route != nil {
		if _, ok := opts.route.eligible(target, now); !ok {
			return ErrCandidateChanged
		}
	} else if opts.requireReady && (target.health(now) != "ready" || target.familyHeld(target.PrimaryFamily(), now)) {
		return errors.New("standby usage became stale or held during the switch, refresh and retry")
	}
	return nil
}

// activate owns the commit. All switch paths and launches use this same
// transaction. The caller already validated the selected file and eligibility.
func (m *Manager) activate(ctx context.Context, tx *sql.Tx, target *record, reason string, opts activationOptions) (result error) {
	if worker, ok := m.provider.(provider.Worker); ok {
		if opts.reapply || opts.relayOnly || opts.restartDaemon || opts.source != nil {
			return errors.New("this activation mode is unsupported for native workers")
		}
		return worker.WithWorkerSwitch(m.root, func() error {
			if err := m.checkWorker(ctx, tx, worker, *target); err != nil {
				return err
			}
			if opts.automatic || opts.route != nil && !opts.explicitNext {
				// A finishing turn can rotate the login between route
				// evaluation and acquisition of the exclusive turn lock.
				if err := m.validateWorkerRoute(tx, *target, opts.automatic); err != nil {
					return err
				}
			} else if _, err := m.validatedSnapshot(*target); err != nil {
				return err
			}
			if err := opts.checkReady(*target); err != nil {
				return err
			}
			if opts.route != nil {
				if err := m.selectWorkerFamily(tx, target, opts.route.family); err != nil {
					return err
				}
			}
			if err := m.selectProfile(tx, target.ID, reason); err != nil {
				return err
			}
			return tx.Commit()
		})
	}
	adapter, ok := m.provider.(provider.Activation)
	if !ok {
		return errors.New("shared-home activation is unsupported for this provider")
	}
	if err := m.checkPendingSwitch(); err != nil {
		return err
	}
	if m.relayRunning != nil {
		running, err := m.relayRunning(m.root)
		if err != nil {
			return errors.New("cannot verify relay status, leaving the working login unchanged")
		}
		if running {
			if opts.reapply {
				return errors.New("stop the relay before reapplying the standalone login")
			}
			if opts.route != nil && !opts.route.relay {
				return ErrCandidateChanged
			}
			if err := opts.checkReady(*target); err != nil {
				return err
			}
			if opts.explicitNext {
				lock, err := adapter.LockCredentials(target.home)
				if err != nil {
					return switchBlocked(err)
				}
				defer lock.Close()
			}
			if opts.source != nil {
				lock, err := m.lockFailureSource(*opts.source)
				if err != nil {
					return err
				}
				defer lock.Close()
			}
			return m.activateRelay(tx, target, reason)
		}
		var abandoned bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)", m.provider.ID()+".before_relay").Scan(&abandoned); err != nil {
			return err
		}
		if abandoned {
			return errors.New("relay ended unexpectedly, reopen the manager before switching")
		}
	}
	if opts.relayOnly {
		return errors.New("a running relay is required for this switch")
	}
	if required, err := m.requiredProxy(ctx, tx, target.ID); err != nil {
		return err
	} else if required {
		return errProxyNeedsRelay
	}
	home, err := m.workingHome(tx)
	if err != nil {
		return err
	}
	incoming, err := m.validatedSnapshot(*target)
	if err != nil {
		return err
	}
	if err := adapter.CheckActivation(home, incoming); err != nil {
		return err
	}
	owner, err := m.workingOwner(tx, home)
	if err != nil {
		return err
	}
	if owner.busy(time.Now()) || target.busy(time.Now()) {
		return ErrProfileBusy
	}
	working := m.newRecord(target.Name, home)
	before, err := m.currentCredential(working)
	if err != nil {
		return err
	}
	if owner.ID == "" && before != nil && !bytes.Equal(before, incoming) {
		return fmt.Errorf("%w, import it first with zai import %s <name>", ErrUnregisteredLogin, m.provider.ID())
	}
	restoring := opts.reapply && target.home != home
	if opts.reapply && owner.ID != target.ID || restoring && before != nil {
		return errCredentialConflict
	}

	// Reopening the same working login needs neither a rewrite nor a daemon
	// restart. The live copy wins over an older stored refresh token.
	if owner.ID == target.ID && !restoring {
		lock, err := adapter.LockCredentials(home)
		if err != nil {
			return switchBlocked(err)
		}
		defer lock.Close()
		if target.home != home || !bytes.Equal(before, incoming) || m.unchanged(working, incoming) != nil {
			return errCredentialConflict
		}
		if err := opts.checkReady(*target); err != nil {
			return err
		}
		if err := m.bindWorkingHome(tx, *target, home, reason); err != nil {
			return err
		}
		return tx.Commit()
	}

	resume, err := m.pauseForActivation(ctx, tx, adapter, home, opts.restartDaemon)
	if err != nil {
		return switchBlocked(err)
	}
	defer func() {
		if err := resume(); err != nil {
			if result == nil {
				result = fmt.Errorf("%w: %w", ErrSwitchRestartFailed, err)
			} else {
				result = errors.Join(result, err)
			}
		}
	}()

	var changes credentialChanges
	defer func() { result = changes.finish(result) }()
	for _, dir := range []string{home, target.home} {
		if err := changes.lock(adapter, dir); err != nil {
			return err
		}
	}
	// The daemon may have rotated the outgoing grant during shutdown. Read
	// that final version under auth.lock and match it to its catalog owner.
	previous, err := m.currentCredential(working)
	if err != nil {
		return err
	}
	if opts.source != nil && (owner.ID != opts.source.ID || !owner.Active ||
		previous == nil || !hmac.Equal(m.digest(previous), opts.source.digest)) {
		return ErrUsageDiscarded
	}
	if restoring {
		if previous != nil {
			return errCredentialConflict
		}
	} else if owner.ID != "" {
		if opts.route != nil && !opts.explicitNext && (!owner.Active || !bytes.Equal(previous, before)) {
			return ErrCandidateChanged
		}
		accepted, err := m.inspect(&owner)
		missing := owner.Status == "missing" && previous == nil && before == nil
		if (err != nil && !missing) || !bytes.Equal(previous, accepted) {
			return errors.New("working login no longer matches its saved profile, leaving it unchanged")
		}
		if reason == "quota" || reason == "pool_quota" || reason == "auth_required" || reason == "refresh_failures" {
			policy, err := m.readPolicy(tx)
			if err != nil {
				return err
			}
			if !owner.Active || m.switchReason(owner, policy, time.Now(), false) != reason {
				return errors.New("working login changed, refresh usage before automatic switching")
			}
		}
		if err := m.captureOutgoing(tx, adapter, &changes, owner, previous); err != nil {
			return err
		}
	} else if !bytes.Equal(previous, before) {
		return errCredentialConflict
	}
	if err := m.bindWorkingHome(tx, *target, home, reason); err != nil {
		return err
	}
	if !bytes.Equal(previous, incoming) {
		if err := m.recordSwitch(&changes, home, owner.ID, *target, reason, previous); err != nil {
			return err
		}
	}
	if err := m.writeCredential(&changes, working, previous, incoming, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if opts.requireReady && opts.route == nil && reason != "manual" && reason != "launch" {
			policy, err := m.readPolicy(tx)
			if err != nil {
				return err
			}
			if !target.eligibleStandby(owner.Name, policy, time.Now()) {
				return errors.New("standby quota changed during the switch, refresh and retry")
			}
		}
		if err := adapter.CheckActivation(home, incoming); err != nil {
			return err
		}
		if err := changes.checkPaused(adapter); err != nil {
			return err
		}
		if m.unchanged(*target, incoming) != nil || m.unchanged(working, previous) != nil {
			return errCredentialConflict
		}
		if err := opts.checkReady(*target); err != nil {
			return err
		}
		return ctx.Err()
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("could not commit profile switch: %w", err)
	}
	changes.committed = true
	target.home, target.credential = home, working.credential
	return nil
}
