// Package commands implements the local //zai vocabulary for attached chats.
// Transports authenticate the frontend and extract only standalone user turns.
package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/relay/commands/syntax"
)

const Invalid = "Send one command on its own line without attachments. Try `//zai help`."

type Catalog interface {
	DashboardSnapshot(context.Context) (manager.DashboardSnapshot, error)
	CheckUsageByID(context.Context, string) (manager.Profile, error)
}

// Each transport binds a single provider and its own guarded activation.
// Optional operations stay on the attachment that authorized them.
type Handler struct {
	Catalog                   Catalog
	Provider, AuthMode, Label string
	Switch                    func(context.Context, string) (manager.Profile, error)
	Clients                   func() int
	Refill                    func(context.Context, manager.Profile, []string) string
	Acknowledge               func(context.Context) string
}

func (h Handler) help() string {
	help := "ZAI relay commands\n\n" +
		"- `//zai status` or `//zai current` shows the active profile, switch mode and saved quota.\n" +
		"- `//zai list` shows " + h.Label + " profiles and marks the next standby.\n" +
		"- `//zai usage` shows saved balances. Add `refresh` to check without switching.\n"
	if h.Refill != nil {
		help += "- `//zai refill` checks available reset credits. Spending requires a separate confirmation.\n"
	}
	if h.Acknowledge != nil {
		help += "- `//zai acknowledge` confirms that you reviewed an uncertain worker turn before retrying.\n"
	}
	return help + "- `//zai switch NAME` selects a ready profile for every attached window of this provider. Choose only profiles trusted with the conversation."
}

func (h Handler) accepts(p manager.Profile) bool {
	return p.Provider == h.Provider && p.AuthMode == h.AuthMode
}

// Run has no shell, arbitrary argument forwarding or raw error output.
// Names are resolved once and all mutations use stable profile IDs.
func (h Handler) Run(ctx context.Context, line string) string {
	line, _ = syntax.Match(line)
	if line == "" {
		return Invalid
	}
	args := strings.Fields(line)[1:]
	if len(args) == 0 || len(args) == 1 && args[0] == "help" {
		return h.help()
	}
	if args[0] == "acknowledge" {
		if len(args) != 1 {
			return "Use `//zai acknowledge` after reviewing an uncertain turn."
		}
		if h.Acknowledge == nil {
			return "Turn acknowledgement is unavailable for this relay."
		}
		return h.Acknowledge(ctx)
	}
	switch args[0] {
	case "status", "current", "list":
		if len(args) != 1 {
			return Invalid
		}
	case "switch":
		if len(args) != 2 {
			return "Choose a profile from `//zai list` and send `//zai switch NAME`."
		}
	case "usage":
		if len(args) != 1 && !(len(args) == 2 && args[1] == "refresh") {
			return "Use `//zai usage` or `//zai usage refresh`."
		}
	case "refill":
		if h.Refill == nil {
			return h.Label + " does not support reset credits."
		}
	default:
		return "Unknown ZAI command. Try `//zai help`."
	}

	snapshot, err := h.Catalog.DashboardSnapshot(ctx)
	if err != nil {
		return "Cannot read the local catalog. Check the manager dashboard."
	}
	if args[0] == "list" {
		return h.listProfiles(snapshot)
	}
	var active, target manager.Profile
	for _, p := range snapshot.Profiles {
		if !h.accepts(p) {
			continue
		}
		if p.Active {
			active = p
		}
		if args[0] == "switch" && p.Name == args[1] {
			target = p
		}
	}
	if args[0] == "switch" {
		return h.switchProfile(ctx, target)
	}
	if active.ID == "" {
		return "No " + h.Label + " profile selected. Try `//zai list`."
	}
	switch args[0] {
	case "refill":
		return h.Refill(ctx, active, args)
	case "usage":
		if len(args) == 2 {
			p, err := h.Catalog.CheckUsageByID(ctx, active.ID)
			if err != nil || p.ID != active.ID || !h.accepts(p) {
				return "Could not refresh usage. Check the manager dashboard."
			}
			active = p
		}
		return quotaText(active)
	default:
		mode := snapshot.Preview.Policy.Mode + " switching"
		if snapshot.Preview.Family != "" {
			mode += " · quota family " + snapshot.Preview.Family
		}
		if snapshot.Preview.Policy.QuotaPaused {
			mode += " · quota paused"
		}
		if h.Clients != nil {
			mode += fmt.Sprintf(" · attached clients %d", h.Clients())
		}
		return "Relay · " + h.Label + " · " + mode + "\n\n" + quotaText(active)
	}
}

func (h Handler) switchProfile(ctx context.Context, target manager.Profile) string {
	if target.Active {
		return fmt.Sprintf("Relay profile `%s` is already selected.", target.Name)
	}
	if target.ID == "" || !target.Enabled || target.Health != "ready" {
		return "Choose a ready " + h.Label + " profile from `//zai list`. Check its usage in the dashboard if needed."
	}
	p, err := h.Switch(ctx, target.ID)
	if errors.Is(err, provider.ErrWorkerBusy) {
		return "A relay request is in progress. Wait for it to finish before switching."
	}
	if err != nil || p.ID != target.ID || !p.Active || !h.accepts(p) {
		return "Could not switch. Check the profile in the manager dashboard."
	}
	return fmt.Sprintf("Selected `%s` for the next request in all attached windows of this provider. Previous messages may be shared with this profile.", p.Name)
}
