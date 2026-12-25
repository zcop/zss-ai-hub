package cli

import (
	"context"
	"fmt"
	"io"
	"slices"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
)

// Providers opt in to quota commands with their own families and catalog.
type quotaCommands struct {
	providerCommands
	adapter provider.QuotaFamilies
}

func (c quotaCommands) name() string {
	if c.adapter.ID() == "antigravity" {
		return "agy"
	}
	return c.adapter.ID()
}

// A preview must not create the catalog or start a client. Only Codex
// needs to ask the shared HTTPS relay which activation owns a request.
func (c quotaCommands) preview() (*manager.Manager, error) {
	root, err := managerRoot()
	if err != nil {
		return nil, err
	}
	m, err := manager.PreviewCatalog(root, c.adapter)
	if err == nil && c.adapter.ID() == "codex" {
		m.SetRelayRunning(relayRunning)
	}
	return m, err
}

func (c quotaCommands) handle(ctx context.Context, command string, args []string, out io.Writer, asJSON bool) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch command {
	case "switch":
		switch args[0] {
		case "--history":
			return true, c.switchHistory(ctx, args[1:], out, asJSON)
		case "--preview", "--evaluate":
			var options manager.SwitchOptions
			if args[0] == "--evaluate" && c.name() == "codex" && len(args) == 2 && args[1] == "--force" {
				options.RestartDaemon = true
			} else if len(args) != 1 {
				return true, fmt.Errorf("invalid options for zai switch %s %s", c.name(), args[0])
			}
			m, err := c.openManager()
			if err != nil {
				return true, err
			}
			defer m.Close()
			if args[0] == "--preview" {
				return true, switchPreview(ctx, m, c.name(), out, asJSON)
			}
			return true, switchEvaluate(ctx, m, c.name(), options, out, asJSON)
		case "--next":
			return true, c.switchNextCommand(ctx, args[1:], out, asJSON)
		case "--route":
			return true, c.switchRouteCommand(ctx, args[1:], out, asJSON)
		case "--policy":
			return true, c.switchPolicy(ctx, args[1:], out, asJSON)
		case "--failure-binding":
			return true, c.failureBinding(ctx, args[1:], out, asJSON)
		case "--report-failure":
			return true, c.reportFailure(ctx, args[1:], out, asJSON)
		}
	case "enable", "disable":
		if slices.Contains(args, "--family") {
			return true, c.familyHoldCommand(ctx, command, args, out, asJSON)
		}
	case "usage":
		if args[0] == "--cached" {
			return true, c.cachedUsage(ctx, args[1:], out, asJSON)
		}
		if len(args) >= 2 && args[1] == "--record" {
			return true, c.recordUsage(ctx, args, out, asJSON)
		}
	}
	return false, nil
}
