package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"zss.local/zai/internal/manager"
)

func (c codexCommands) runtimeStatus(ctx context.Context, args []string, out io.Writer) error {
	args, jsonOutput := splitJSON(args)
	if len(args) == 1 && args[0] == "--credentials" {
		return c.credentialStatusCommand(out, jsonOutput)
	}
	if len(args) == 1 && (args[0] == "--active" || args[0] == "--switch") {
		return c.switchStatusCommand(ctx, args[0], out, jsonOutput)
	}
	if len(args) > 0 && args[0] == "--check" {
		if len(args) > 2 || len(args) == 2 && args[1] == "" {
			return errors.New("usage: zai status codex --check [profile] [--json]")
		}
		var profile string
		if len(args) == 2 {
			profile = args[1]
		}
		m, err := c.openManager()
		if err != nil {
			return err
		}
		defer m.Close()
		return checkUsage(ctx, m, profile, out, jsonOutput, false)
	}
	if len(args) > 1 || len(args) == 1 && args[0] == "" {
		return errors.New("usage: zai status codex [profile] [--json]")
	}
	var name string
	if len(args) == 1 {
		name = args[0]
	}
	root, err := managerRoot()
	if err != nil {
		return errors.New("cannot locate the manager directory")
	}
	status, err := manager.ReadRuntime(ctx, root, c.adapter, name)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(status)
	}
	check := "idle"
	if status.CheckInProgress {
		check = "in progress"
	}
	label := accountLabel(status.Account)
	if status.Account.Active && status.Account.Status != "saved" {
		label = "Active (" + label + ")"
	}
	_, err = fmt.Fprintf(out, "Codex %s\t%s\nDaemon %s\tProfile check %s\n",
		status.Account.Name, label, status.Daemon, check)
	return err
}
