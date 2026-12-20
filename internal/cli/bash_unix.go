//go:build linux || darwin

package cli

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
)

// Administrative commands bypass the catalog. Chat may fall back to the
// native client only when its working and selected profiles permit it.
func bashLaunch(ctx context.Context, args []string, terminal manager.Terminal) error {
	a := codex.Adapter{}
	if a.NativeBashCommand(args) {
		return a.LaunchNative(ctx, args, terminal)
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	running, err := relay.Running(root)
	if err != nil {
		return errors.New("cannot check the relay, use zai status relay or command codex for a direct launch")
	}
	if !running {
		if err := checkBashNativeRoute(ctx, root, a); err != nil {
			return err
		}
		return a.LaunchNative(ctx, args, terminal)
	}
	home, err := manager.ReadWorkingHome(root, a)
	if err != nil {
		return err
	}
	err = relay.Launch(ctx, root, func(ctx context.Context, address, certFile, token string) error {
		return a.LaunchBashRelay(ctx, home, address, certFile, token, args, terminal)
	})
	if errors.Is(err, relay.ErrProxyRunning) {
		if err := checkBashNativeRoute(ctx, root, a); err != nil {
			return err
		}
		return a.Launch(ctx, home, args, terminal)
	}
	return err
}

func checkBashNativeRoute(ctx context.Context, root string, a codex.Adapter) error {
	catalog, err := manager.PreviewCatalog(root, a)
	if err != nil {
		return err
	}
	defer catalog.Close()
	return catalog.CheckNativeRoute(ctx)
}
