package cli

import (
	"context"
	"fmt"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
)

type codexCommands struct {
	adapter codex.Adapter
}

func (c codexCommands) run(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	switch command {
	case "status":
		return c.runtimeStatus(ctx, args, terminal.Out)
	case "login", "relogin", "launch", "import":
		if command == "launch" && len(args) > 0 && args[0] == "--relay" {
			return relayCommand(ctx, command, args[1:], terminal)
		}
		if command == "import" && len(args) > 0 && args[0] == "--manager" {
			return c.importManager(ctx, args[1:], terminal.Out)
		}
		if command == "import" {
			flags, _ := splitJSON(args)
			if len(flags) > 0 && flags[0] == "--installation-ids" {
				return c.importInstallationIDs(ctx, args, terminal.Out)
			}
		}
		if command == "launch" && (len(args) == 0 || args[0] == "--") {
			return c.runProfileCommand(ctx, command, "", args, terminal)
		}
		if len(args) == 0 || args[0] == "" {
			if command == "import" {
				return errImportUsage
			}
			return fmt.Errorf("usage: zai %s codex <profile>", command)
		}
		return c.runProfileCommand(ctx, command, args[0], args[1:], terminal)
	default:
		return c.accountCommand(ctx, command, args, terminal.Out)
	}
}

func (c codexCommands) openManager() (*manager.Manager, error) {
	root, err := managerRoot()
	if err != nil {
		return nil, err
	}
	adapter := c.adapter
	if state, err := relay.Status(root); err == nil && state.Proxy {
		endpoint, err := relay.ProxyURL(root)
		if err != nil {
			return nil, err
		}
		adapter, err = codex.LegacyProxyAdapter(endpoint)
		if err != nil {
			return nil, err
		}
	}
	return openCodexManager(root, adapter)
}

func openCodexManager(root string, adapter codex.Adapter) (*manager.Manager, error) {
	m, err := manager.New(root, adapter)
	if err != nil {
		return nil, err
	}
	m.SetRelayRunning(relayRunning)
	if err = m.RecoverRelay(context.Background()); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}
