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

func (c quotaCommands) switchRouteCommand(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	families := c.adapter.Families()
	codex := c.adapter.ID() == "codex"
	name, force := c.name(), ""
	if codex {
		force = " [--force]"
	}
	usage := fmt.Errorf("usage: zai switch %s --route %s|%s [--fallback strict-family|same-family-first|same-account-first] [--apply%s] [--json]", name, families.Primary, families.Alternate, force)
	if len(args) == 0 || (args[0] != families.Primary && args[0] != families.Alternate) {
		return usage
	}
	family, fallback, apply := args[0], "", false
	var options manager.SwitchOptions
	for args = args[1:]; len(args) > 0; args = args[1:] {
		switch {
		case args[0] == "--apply" && !apply:
			apply = true
		case args[0] == "--force" && codex && !options.RestartDaemon:
			options.RestartDaemon = true
		case args[0] == "--fallback" && len(args) >= 2 && fallback == "":
			fallback = args[1]
			if !manager.ValidFamilyFallback(fallback) {
				return usage
			}
			args = args[1:]
		default:
			return usage
		}
	}
	if options.RestartDaemon && !apply {
		return usage
	}
	var m *manager.Manager
	var err error
	if apply {
		m, err = c.openManager()
	} else {
		m, err = c.preview()
	}
	if err != nil {
		return err
	}
	defer m.Close()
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
		_, writeErr = fmt.Fprintln(out, switchExplanation(route.BlockedReason, name))
	}
	return errors.Join(err, writeErr)
}

func (c quotaCommands) familyHoldCommand(ctx context.Context, command string, args []string, out io.Writer, asJSON bool) error {
	families := c.adapter.Families()
	usage := fmt.Errorf("use zai disable %[1]s <profile|@id> --for <duration> --family %[2]s|%[3]s or zai enable %[1]s <profile|@id> --clear-hold --family %[2]s|%[3]s", c.name(), families.Primary, families.Alternate)
	if len(args) < 4 || args[0] == "" {
		return usage
	}
	family := args[len(args)-1]
	if args[len(args)-2] != "--family" || (family != families.Primary && family != families.Alternate) {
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
