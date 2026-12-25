package cli

import (
	"context"
	"errors"
	"io"
	"slices"

	"zss.local/zai/internal/diagnostics"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/services"
)

func monitorCommand(ctx context.Context, command string, args []string, out io.Writer) error {
	root, err := managerRoot()
	if err != nil {
		return err
	}
	if command == monitor.ChildCommand && len(args) == 0 {
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		agy, err := (agyCommands{}).openManager()
		if err != nil {
			return err
		}
		defer agy.Close()
		refresh := m.MonitorRefresh
		agyRefresh := agy.MonitorRefresh
		if monitor.WatchRequested() {
			refresh = monitor.WatchRefresh(m, &codex.QuotaLogWatch{})
			agyRefresh = monitor.WatchRefresh(agy, &antigravity.QuotaLogWatch{})
		}
		return monitor.Run(ctx, root, diagnostics.MonitorRefresh(refresh), diagnostics.MonitorRefresh(agyRefresh))
	}
	args, jsonOutput := splitJSON(args)
	if command == "start" {
		if len(args) > 0 && args[0] == "monitor" && slices.Contains(args[1:], "--watch") &&
			slices.ContainsFunc(args[1:], func(arg string) bool {
				return arg == "--foreground" || arg == "--once" || arg == "--no-rotate" || arg == "--poll" || arg == "--provider"
			}) {
			return quotaWatchCommand(ctx, args[1:], out, jsonOutput)
		}
		return startServices(ctx, args, out, jsonOutput)
	}
	if len(args) != 1 || args[0] != "monitor" {
		return errors.New("usage: zai stop|status monitor [--json]")
	}
	var state monitor.State
	switch command {
	case "stop":
		state, err = monitor.Stop(ctx, root)
	case "status":
		state, err = monitor.Status(root)
	default:
		return errors.New("invalid monitor command")
	}
	if err != nil {
		return err
	}
	return writeServices(out, services.State{Monitor: state}, jsonOutput)
}
