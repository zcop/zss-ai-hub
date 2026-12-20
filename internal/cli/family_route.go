package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"zss.local/zai/internal/manager"
)

const routeUsage = "usage: zai switch codex --route codex|review [--fallback strict-family|same-family-first|same-account-first] [--apply [--force]] [--json]"

func (c codexCommands) switchRoute(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	if len(args) == 0 || (args[0] != "codex" && args[0] != "review") {
		return errors.New(routeUsage)
	}
	family, fallback, apply := args[0], "", false
	var options manager.SwitchOptions
	for args = args[1:]; len(args) > 0; args = args[1:] {
		switch {
		case args[0] == "--apply" && !apply:
			apply = true
		case args[0] == "--force" && !options.RestartDaemon:
			options.RestartDaemon = true
		case args[0] == "--fallback" && len(args) >= 2 && fallback == "":
			fallback = args[1]
			if !manager.ValidFamilyFallback(fallback) {
				return errors.New(routeUsage)
			}
			args = args[1:]
		default:
			return errors.New(routeUsage)
		}
	}
	if options.RestartDaemon && !apply {
		return errors.New(routeUsage)
	}
	var m *manager.Manager
	var err error
	if apply {
		m, err = c.openManager()
	} else {
		var root string
		root, err = managerRoot()
		if err == nil {
			m, err = manager.PreviewCatalog(root, c.adapter)
		}
	}
	if err != nil {
		return err
	}
	defer m.Close()
	m.SetRelayRunning(relayRunning)
	route, err := m.ResolveRouteWithOptions(ctx, family, fallback, apply, options)
	if err != nil && route.Outcome == "" {
		return err
	}
	if asJSON {
		return errors.Join(err, json.NewEncoder(out).Encode(struct {
			Route manager.RouteResult `json:"route"`
		}{route}))
	}
	_, writeErr := fmt.Fprintf(out, "Preferred %s\tFallback %s\tSelected %s\tActive %s\tRoute profile %s\t%s\n",
		route.PreferredFamily, route.Fallback, displayName(route.SelectedFamily), displayName(route.Active), displayName(route.Candidate), route.Outcome)
	if writeErr == nil && route.BlockedReason != "" {
		_, writeErr = fmt.Fprintln(out, switchExplanation(route.BlockedReason))
	}
	return errors.Join(err, writeErr)
}

func (c codexCommands) familyHoldCommand(ctx context.Context, command string, args []string, out io.Writer, asJSON bool) error {
	usage := errors.New("use zai disable codex <profile|@id> --for <duration> --family codex|review or zai enable codex <profile|@id> --clear-hold --family codex|review")
	if len(args) < 4 || args[0] == "" {
		return usage
	}
	family := args[len(args)-1]
	if args[len(args)-2] != "--family" || (family != "codex" && family != "review") {
		return usage
	}
	var duration time.Duration
	if command == "enable" {
		if len(args) != 4 || args[1] != "--clear-hold" {
			return usage
		}
	} else {
		if len(args) != 5 || args[1] != "--for" {
			return usage
		}
		var err error
		duration, err = time.ParseDuration(args[2])
		if err != nil || duration <= 0 {
			return errors.New("use a positive hold duration such as 30m or 2h")
		}
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	profile, err := m.SetFamilyHold(ctx, args[0], family, duration)
	if err != nil {
		return err
	}
	if asJSON {
		return writeAccount(out, profile)
	}
	if duration == 0 {
		_, err = fmt.Fprintf(out, "Cleared %s hold on %s.\n", family, profile.Name)
	} else {
		_, err = fmt.Fprintf(out, "Held %s for %s until %s.\n", family, profile.Name, usageTime(profile.FamilyHolds[family]))
	}
	return err
}
