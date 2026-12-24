package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

// Resolve references only inside the selected provider's manager. A request
// bound to @ID must never fall back to a profile name after a rename.
func editProfile(ctx context.Context, c providerCommands, command string, args []string, out io.Writer, jsonOutput bool) error {
	_, agy := c.(agyCommands)
	usage := errors.New("invalid profile options, see zai --help")
	if agy {
		usage = errors.New("unsupported Antigravity profile options, see zai --help")
	}
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return usage
	}
	priority := len(args) == 2 && args[1] == "--priority"
	var interval time.Duration
	switch command {
	case "usage":
		if len(args) != 3 || args[1] != "--interval" {
			return usage
		}
		var err error
		interval, err = manager.ParseRefreshInterval(args[2])
		if err != nil {
			return err
		}
	case "enable":
		if !priority && len(args) != 1 && (len(args) != 2 || args[1] != "--clear-hold" && (agy || args[1] != "--clear-bad")) {
			return usage
		}
	case "disable":
		if !priority && len(args) != 1 && (len(args) != 3 || args[1] != "--for") {
			return usage
		}
	case "rename":
		if len(args) != 2 {
			return usage
		}
	case "remove", "restore":
		if len(args) != 1 {
			return usage
		}
	default:
		return usage
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	name := args[0]
	id, byID := strings.CutPrefix(name, "@")
	var account manager.Profile
	var action string
	switch command {
	case "usage":
		if byID {
			account, err = m.SetRefreshIntervalByID(ctx, id, interval)
		} else {
			account, err = m.SetRefreshInterval(ctx, name, interval)
		}
		if err == nil && !jsonOutput {
			_, err = fmt.Fprintf(out, "Usage check interval for %s is %s\n", account.Name, ui.CheckInterval(account.RefreshInterval()))
			return err
		}
	case "rename":
		action = "Renamed"
		if byID {
			account, err = m.RenameByID(ctx, id, args[1])
		} else {
			account, err = m.Rename(ctx, name, args[1])
		}
	case "remove":
		action = "Removed"
		if byID {
			account, err = m.RemoveByID(ctx, id)
		} else {
			account, err = m.Remove(ctx, name)
		}
	case "restore":
		action = "Restored"
		if byID {
			account, err = m.RestoreByID(ctx, id)
		} else {
			account, err = m.Restore(ctx, name)
		}
	case "enable", "disable":
		if priority {
			set := command == "enable"
			if byID {
				account, err = m.SetPriorityByID(ctx, id, set)
			} else {
				account, err = m.SetPriority(ctx, name, set)
			}
			if err == nil && !jsonOutput {
				_, err = fmt.Fprintf(out, "%s\t%s\tpriority=%t\n", account.Provider, account.Name, account.Priority)
				return err
			}
			break
		}
		action = "Enabled"
		if command == "disable" {
			action = "Disabled"
		}
		if command == "enable" && len(args) == 2 && args[1] == "--clear-bad" {
			action = "Cleared manager holds and failure count for"
			account, err = m.ClearBad(ctx, name)
		} else if command == "enable" && len(args) == 2 {
			action = "Cleared hold on"
			if byID {
				account, err = m.ClearHoldByID(ctx, id)
			} else {
				account, err = m.ClearHold(ctx, name)
			}
		} else if command == "disable" && len(args) == 3 {
			duration, parseErr := time.ParseDuration(args[2])
			if parseErr != nil {
				return errors.New("use a duration such as 30m or 2h")
			}
			if byID {
				account, err = m.CooldownByID(ctx, id, duration)
			} else {
				account, err = m.Cooldown(ctx, name, duration)
			}
			action = "Temporarily disabled"
		} else if byID {
			account, err = m.SetEnabledByID(ctx, id, command == "enable")
		} else {
			account, err = m.SetEnabled(ctx, name, command == "enable")
		}
	}
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeAccount(out, account)
	}
	if agy {
		_, err = fmt.Fprintf(out, "%s\t%s\t%s\n", account.Provider, account.Name, accountLabel(account))
	} else {
		_, err = fmt.Fprintf(out, "%s Codex profile %s\n", action, account.Name)
	}
	return err
}
