//go:build linux || darwin

package relay

import (
	"context"
	"errors"
	"os/signal"
	"sync"
	"syscall"
)

// LaunchTemporary owns its worker and attachment for the lifetime of the
// caller's Codex window. If a background worker won the startup race, attach
// through its normal control connection.
func LaunchTemporary(ctx context.Context, service Service, provider Provider, launch LaunchFunc) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	root := service.Root()
	starter, err := lockStartup(ctx, root)
	if err != nil {
		return err
	}
	unlock := sync.OnceValue(starter.Close)
	defer unlock()
	current, _, err := request(ctx, root, inspect)
	if err != nil {
		return err
	}
	if current.State.Status != "stopped" {
		if err := unlock(); err != nil {
			return err
		}
		return Launch(ctx, root, launch)
	}
	transport := upstream()
	defer transport.CloseIdleConnections()
	err = serveRelay(ctx, service, provider, transport, unlock, launch)
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	return err
}
