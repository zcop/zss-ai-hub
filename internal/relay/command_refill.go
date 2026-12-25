package relay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"zss.local/zai/internal/manager"
)

const (
	refillHint      = "Send `//zai refill` in this window first. Use the exact confirmation shown for the credit you want to spend."
	refillUncertain = "The reset outcome is uncertain. Check `//zai refill` before trying again."
)

// A preview lives only on this attachment. Consume it before a confirmed
// attempt so a repeated turn or a lost reply cannot trigger another attempt.
type commandSession struct {
	attached context.Context
	states   turnStates
	mu       sync.Mutex
	profile  string
	until    time.Time
	credits  map[string]bool
}

func (c *commandSession) refill(ctx context.Context, backend Backend, active manager.Profile, args []string) string {
	if len(args) != 1 && !(len(args) == 4 && args[1] == "confirm") {
		return refillHint
	}
	if !c.mu.TryLock() {
		return "A reset credit check is already running in this window."
	}
	defer c.mu.Unlock()
	confirm := len(args) == 4
	credit := ""
	if confirm {
		credit = args[3]
		if args[2] != active.ID || c.profile != active.ID || !c.credits[credit] || !time.Now().Before(c.until) {
			return refillHint
		}
	}
	c.credits = nil
	result, err := backend.RelayRefill(ctx, active.ID, credit, confirm)
	if err != nil || result.ProfileID != active.ID {
		switch {
		case errors.Is(err, manager.ErrRefillUnknown):
			return refillUncertain
		case errors.Is(err, manager.ErrRefillRoute):
			return "Could not use the assigned proxy. Check Proxy Manager, then run `//zai refill`."
		case errors.Is(err, manager.ErrRefillRead):
			return "Could not read reset credits. Check the login and connection."
		case errors.Is(err, manager.ErrRefillUnsupported):
			return "Reset credits are unavailable for this route on this platform."
		case errors.Is(err, manager.ErrRefillUnavailable):
			return "Credit expired or unavailable. Run `//zai refill` to check again."
		case errors.Is(err, manager.ErrProfileBusy):
			return "Another check is running. Try `//zai refill` again shortly."
		case errors.Is(err, manager.ErrProfileUnavailable), errors.Is(err, manager.ErrUsageDiscarded):
			return "Profile changed. Run `//zai refill` to check again."
		case confirm:
			return refillUncertain
		}
		return "Could not check reset credits. Review the profile in the manager dashboard."
	}
	if confirm {
		switch result.Outcome {
		case "reset":
			return "Usage refilled. Use `//zai usage refresh` to check the balance."
		case "alreadyRedeemed":
			return "This credit was already used."
		case "nothingToReset":
			return "No usage window currently needs a reset."
		case "noCredit":
			return "No reset credits are available."
		default:
			return refillUncertain
		}
	}
	if result.AvailableCount == nil {
		return "Codex did not report reset credit availability."
	}
	var reply strings.Builder
	fmt.Fprintf(&reply, "`%s` · available reset credits %d", active.Name, *result.AvailableCount)
	if *result.AvailableCount <= 0 {
		return reply.String()
	}
	now := time.Now()
	c.profile, c.until, c.credits = active.ID, now.Add(5*time.Minute), make(map[string]bool)
	for _, item := range result.Credits {
		if item.Status != "available" || item.ResetType != "codexRateLimits" ||
			item.ExpiresAt != nil && !item.ExpiresAt.After(now) {
			continue
		}
		if len(c.credits) == 0 {
			reply.WriteString("\n\nSpending a credit is irreversible. Confirm one credit in this window within five minutes.\n")
		}
		c.credits[item.ID] = true
		fmt.Fprintf(&reply, "\n- `//zai refill confirm %s %s`", active.ID, item.ID)
		if item.ExpiresAt != nil {
			fmt.Fprintf(&reply, " · expires %s", item.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"))
		}
	}
	if len(c.credits) == 0 {
		reply.WriteString("\n\nCodex supplied no usable credit IDs.")
	}
	return reply.String()
}
