package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

func (c codexCommands) accountCommand(ctx context.Context, command string, args []string, out io.Writer) error {
	args, jsonOutput := splitJSON(args)
	if command == "switch" && len(args) > 0 && args[0] == "--storage" {
		return c.setCredentialStorage(ctx, args[1:], out, jsonOutput)
	}
	if command == "switch" && len(args) == 1 && args[0] == "--ack-restart" {
		return c.acknowledgeWatch(ctx, out, jsonOutput)
	}
	if command == "usage" && len(args) > 0 && (args[0] == "--active" || args[0] == "--app-server" ||
		len(args) == 2 && args[1] == "--app-server") {
		return c.selectedUsageCommand(ctx, args, out, jsonOutput)
	}
	if command == "usage" && len(args) > 0 && args[0] == "--start-weekly" {
		if len(args) != 1 {
			return errors.New("usage: zai usage codex --start-weekly [--json]")
		}
		m, err := c.openManager()
		if err != nil {
			return err
		}
		defer m.Close()
		return startWeeklyWindows(ctx, m, out, jsonOutput)
	}
	if command == "switch" && len(args) > 0 && args[0] == "--home" {
		return c.workingHomeCommand(ctx, args[1:], out, jsonOutput)
	}
	if command == "switch" && len(args) == 1 && args[0] == "--capture" {
		return c.captureWorkingCommand(ctx, out, jsonOutput)
	}
	if command == "switch" && len(args) > 0 && args[0] == "--apply-active" {
		if len(args) > 2 || len(args) == 2 && args[1] != "--force" {
			return errors.New("usage: zai switch codex --apply-active [--force] [--json]")
		}
		return c.reapplyWorkingCommand(ctx, out, jsonOutput, len(args) == 2)
	}
	if command == "switch" && len(args) > 1 && args[0] == "--history" {
		return c.limitedSwitchHistory(ctx, args[1:], out, jsonOutput)
	}
	if command == "usage" && len(args) == 1 && args[0] == "--refill" {
		return c.activeRefillCommand(ctx, out, jsonOutput)
	}
	if command == "models" {
		return c.modelCommand(ctx, args, out, jsonOutput)
	}
	if len(args) > 0 && command == "usage" && args[0] == "--cached" {
		return c.cachedUsage(ctx, args[1:], out, jsonOutput)
	}
	if len(args) > 0 && command == "switch" && args[0] == "--route" {
		return c.switchRoute(ctx, args[1:], out, jsonOutput)
	}
	if len(args) > 0 && command == "switch" {
		switch args[0] {
		case "--next":
			return switchNextCommand(ctx, c, c.adapter.Families(), args[1:], out, jsonOutput)
		case "--failure-binding":
			return c.failureBinding(ctx, args[1:], out, jsonOutput)
		case "--report-failure":
			return c.reportFailure(ctx, args[1:], out, jsonOutput)
		}
	}
	if (command == "enable" || command == "disable") && slices.Contains(args, "--family") {
		return c.familyHoldCommand(ctx, command, args, out, jsonOutput)
	}
	if command == "usage" && len(args) > 0 && args[0] == "--due" {
		if len(args) != 1 {
			return errors.New("usage: zai usage codex --due [--json]")
		}
		return c.checkDueProfile(ctx, out, jsonOutput)
	}
	var switchOptions manager.SwitchOptions
	switch command {
	case "whoami":
		if len(args) > 1 || len(args) == 1 && args[0] == "" {
			return fmt.Errorf("usage: zai %s codex [profile] [--json]", command)
		}
	case "enable", "disable", "rename", "remove", "restore":
		return editProfile(ctx, c, command, args, out, jsonOutput)
	case "usage":
		if len(args) >= 2 && args[1] == "--record" {
			return c.recordUsage(ctx, args, out, jsonOutput)
		}
		if len(args) >= 2 && args[1] == "--interval" {
			return editProfile(ctx, c, command, args, out, jsonOutput)
		}
		if len(args) >= 2 && args[1] == "--refill" {
			m, err := c.openManager()
			if err != nil {
				return err
			}
			defer m.Close()
			return refillCommand(ctx, m, args, out, jsonOutput)
		}
		if len(args) > 1 || len(args) == 1 && args[0] == "" {
			return errors.New("usage: zai usage codex [profile] [--json]")
		}
	case "switch":
		if len(args) > 0 && args[0] == "--preset" {
			return c.switchPreset(ctx, args[1:], out, jsonOutput)
		}
		if len(args) > 1 && args[len(args)-1] == "--force" &&
			(args[0] == "--evaluate" || !strings.HasPrefix(args[0], "-")) {
			switchOptions.RestartDaemon = true
			args = args[:len(args)-1]
		}
		if len(args) == 0 || (args[0] != "--policy" && len(args) != 1) {
			return errors.New("usage: zai switch codex <profile> | --preview | --evaluate | --next | --history | --policy | --preset | --route")
		}
	default:
		return fmt.Errorf("unsupported Codex command %s", command)
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	switch command {
	case "usage":
		return showUsage(ctx, m, name, out, jsonOutput)
	case "whoami":
		return showIdentity(ctx, m, name, out, jsonOutput)
	case "switch":
		switch name {
		case "--policy":
			return switchPolicy(ctx, m, args[1:], out, jsonOutput, false)
		case "--history":
			return switchHistory(ctx, m, out, jsonOutput)
		case "--preview":
			return switchPreview(ctx, m, out, jsonOutput)
		case "--evaluate":
			return switchEvaluate(ctx, m, switchOptions, out, jsonOutput)
		}
	}
	account, err := m.SwitchProfile(ctx, name, switchOptions)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeAccount(out, account)
	}
	_, err = fmt.Fprintf(out, "Activated Codex profile %s\n", account.Name)
	return err
}

func showIdentity(ctx context.Context, m *manager.Manager, name string, out io.Writer, jsonOutput bool) error {
	lookup := m.Identity
	if profileID, byID := strings.CutPrefix(name, "@"); byID {
		lookup, name = m.IdentityByID, profileID
	}
	id, err := lookup(ctx, name)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(struct {
			Identity manager.AccountIdentity `json:"identity"`
		}{id})
	}
	providerName := "Codex"
	if id.Provider == "antigravity" {
		providerName = "AGY"
	}
	if _, err := fmt.Fprintf(out, "%s profile %s (%s)\n", providerName, id.Name, id.AuthMode); err != nil {
		return err
	}
	for _, pair := range [][2]string{{"Email", id.Email}, {"User", id.UserID}, {"Workspace", id.WorkspaceID}, {"Plan", id.Plan}} {
		if pair[1] != "" {
			if _, err := fmt.Fprintf(out, "%s\t%s\n", pair[0], pair[1]); err != nil {
				return err
			}
		}
	}
	if id.ExpiresAt != nil {
		_, err = fmt.Fprintf(out, "Expires\t%s\n", id.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return err
}
