package codex

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"zss.local/zai/internal/manager/provider"
)

var (
	errDaemonSocket  = errors.New("cannot verify the Codex daemon control socket for this home")
	errDaemonUnknown = errors.New("could not confirm the Codex daemon is idle, close Codex and retry")
	errDaemonBusy    = provider.ErrDaemonBusy
	errDaemonRunning = errors.New("Codex daemon is still running or restarted, check its status")
)

// PauseForRenewal returns a cleanup function for the caller to defer on both
// commit and rollback. Never start a daemon for a previously daemonless home.
func (a Adapter) PauseForRenewal(ctx context.Context, home string) (func() error, error) {
	running, err := idleDaemon(ctx, home)
	return a.pauseDaemon(home, running, err)
}

func (a Adapter) PauseForForcedSwitch(ctx context.Context, home string) (func() error, error) {
	running, err := runningDaemon(ctx, home)
	return a.pauseDaemon(home, running, err)
}

func (a Adapter) pauseDaemon(home string, running bool, err error) (func() error, error) {
	if err != nil {
		return nil, err
	}
	if !running {
		return func() error { return nil }, nil
	}
	return a.stopAndRestoreDaemon(home)
}

// Return true only for an inspected idle listener, false for an absent one.
func idleDaemon(ctx context.Context, home string) (bool, error) {
	return inspectDaemon(ctx, home, func(rpc *daemonRPC) error { return rpc.checkThreads(home) })
}

// An explicit restart can interrupt a busy daemon once its identity is verified.
func runningDaemon(ctx context.Context, home string) (bool, error) {
	return inspectDaemon(ctx, home, func(rpc *daemonRPC) error { return rpc.initialize(home) })
}

// Report an absent listener separately from one that could not be inspected.
func inspectDaemon(ctx context.Context, home string, probe func(*daemonRPC) error) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	path, socket, err := daemonSocket(home)
	if err != nil || socket == nil {
		return false, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	result := withDaemonRPC(probeCtx, path, probe)
	// A replacement listener has not been inspected and must not be stopped.
	_, current, err := daemonSocket(home)
	if err != nil || current == nil || !os.SameFile(socket, current) {
		return false, errDaemonUnknown
	}
	if result != nil {
		return false, result
	}
	if err := probeCtx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

// CheckPaused rechecks the daemon immediately before replacing credentials.
// A missing socket is the only state in which a write may proceed.
func (Adapter) CheckPaused(home string) error {
	_, socket, err := daemonSocket(home)
	if err != nil {
		return err
	}
	if socket != nil {
		return errDaemonRunning
	}
	return nil
}

func (a Adapter) stopAndRestoreDaemon(home string) (func() error, error) {
	// Once shutdown starts, finish it and allow recovery even if the caller
	// context was cancelled. No process is killed directly.
	resume := sync.OnceValue(func() error {
		if err := daemonCommand(home, "start"); err != nil {
			return err
		}
		if _, socket, err := daemonSocket(home); err != nil || socket == nil {
			return errors.New("could not verify the Codex daemon restart")
		}
		return nil
	})
	stopped, err := a.stopDaemon(home)
	if err != nil {
		if stopped {
			// The daemon went away even though the CLI reported a failure.
			return nil, errors.Join(err, resume())
		}
		return nil, err
	}
	return resume, nil
}

func (a Adapter) stopDaemon(home string) (bool, error) {
	err := daemonCommand(home, "stop")
	// The command can exit before the daemon has removed its socket.
	deadline := time.Now().Add(3 * time.Second)
	checkErr := a.CheckPaused(home)
	for errors.Is(checkErr, errDaemonRunning) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		checkErr = a.CheckPaused(home)
	}
	return checkErr == nil, errors.Join(err, checkErr)
}

func daemonCommand(home, action string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd, err := command(ctx, "app-server", "daemon", action)
	if err != nil {
		return err
	}
	cmd.Env = profileEnvironment(home)
	if err := cmd.Run(); err != nil {
		return errors.New("could not " + action + " the Codex daemon, check its status")
	}
	return nil
}
