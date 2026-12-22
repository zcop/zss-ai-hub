package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

type skippedCheck struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func (c codexCommands) selectedUsageCommand(ctx context.Context, args []string, out io.Writer, jsonOutput bool) error {
	var name string
	appServer := false
	for _, arg := range args {
		switch {
		case arg == "--active" && args[0] == arg && len(args) <= 2:
		case arg == "--app-server" && !appServer:
			appServer = true
		case len(args) == 2 && args[0] != "--active" && arg != "" && !strings.HasPrefix(arg, "-") && name == "":
			name = arg
		default:
			return errors.New("usage: zai usage codex --active [--app-server] or zai usage codex [profile|@id] --app-server")
		}
	}
	if len(args) > 2 || len(args) == 2 && !appServer {
		return errors.New("usage: zai usage codex --active [--app-server] or zai usage codex [profile|@id] --app-server")
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	p, err := m.RefreshSelectedUsage(ctx, name, appServer)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeAccount(out, p)
	}
	return printUsage(out, p)
}

func showUsage(ctx context.Context, m *manager.Manager, name string, out io.Writer, jsonOutput bool) error {
	return checkUsage(ctx, m, name, out, jsonOutput, true)
}

func (c codexCommands) cachedUsage(ctx context.Context, args []string, out io.Writer, jsonOutput bool) error {
	var target string
	if len(args) == 1 && args[0] != "" && !strings.HasPrefix(args[0], "-") {
		target = args[0]
	} else if len(args) != 0 {
		return errors.New("usage: zai usage codex --cached [profile|@id] [--json]")
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	m, err := manager.PreviewCatalog(root, c.adapter)
	if err != nil {
		return err
	}
	defer m.Close()
	return printCachedUsage(ctx, m, target, out, jsonOutput)
}
func printCachedUsage(ctx context.Context, m *manager.Manager, target string, out io.Writer, jsonOutput bool) error {
	report, err := m.CachedUsage(ctx, target)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(report)
	}
	if _, err := fmt.Fprintln(out, "Cached usage"); err != nil {
		return err
	}
	if err := printUsage(out, report.Account); err != nil {
		return err
	}
	if e := report.PoolEvaluation; e != nil {
		result := "insufficient evidence"
		switch {
		case !e.Fresh:
			result = "no current reading"
		case e.Triggered:
			result = "threshold reached"
		case e.ReplacementUsable:
			result = "has capacity"
		}
		_, err = fmt.Fprintf(out, "  Pool rules %s (%s)\t%s\n", e.Pools, e.Match, result)
		if err != nil {
			return err
		}
	}
	return printExternalUsage(out, report.ExternalUsage)
}

func (c codexCommands) checkDueProfile(ctx context.Context, out io.Writer, asJSON bool) error {
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	return printDue(ctx, m, out, asJSON)
}
func printDue(ctx context.Context, m *manager.Manager, out io.Writer, asJSON bool) error {
	profile, ran, err := m.RefreshDueProfile(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		result := struct {
			Refreshed bool             `json:"refreshed"`
			Account   *manager.Profile `json:"account,omitempty"`
			Reason    string           `json:"reason,omitempty"`
		}{Refreshed: ran}
		if ran {
			result.Account = &profile
		} else {
			result.Reason = "no_due_account"
		}
		return json.NewEncoder(out).Encode(result)
	}
	if ran {
		return printUsage(out, profile)
	}
	_, err = fmt.Fprintln(out, "No profile is due for a usage check.")
	return err
}

func checkUsage(ctx context.Context, m *manager.Manager, name string, out io.Writer, jsonOutput, evaluateSwitch bool) error {
	byName, byID := m.CheckUsage, m.CheckUsageByID
	if evaluateSwitch {
		byName, byID = m.RefreshUsage, m.RefreshUsageByID
	}
	if name != "" {
		check, target := byName, name
		if id, ok := strings.CutPrefix(name, "@"); ok {
			check, target = byID, id
		}
		profile, err := check(ctx, target)
		if err != nil {
			return err
		}
		if jsonOutput {
			return writeAccount(out, profile)
		}
		return printUsage(out, profile)
	}

	accounts, err := m.Accounts()
	if err != nil {
		return err
	}
	checked := make(map[string]bool)
	var skipped []skippedCheck
	for _, account := range accounts {
		if !account.Enabled {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var profile manager.Profile
		reason := ""
		if evaluateSwitch && account.CooldownUntil != nil {
			reason = "cooldown"
		} else {
			profile, err = byID(ctx, account.ID)
			switch {
			case errors.Is(err, manager.ErrProfileBusy):
				reason = "busy"
			case errors.Is(err, manager.ErrProfileUnavailable), errors.Is(err, manager.ErrUsageDiscarded):
				reason = "changed"
			case err != nil:
				return err
			}
		}
		if reason != "" {
			if jsonOutput {
				skipped = append(skipped, skippedCheck{ID: account.ID, Name: account.Name, Reason: reason})
			} else if _, err := fmt.Fprintf(out, "%s\t%s\tSkipped (%s)\n", account.Provider, account.Name, reason); err != nil {
				return err
			}
			continue
		}
		if jsonOutput {
			checked[profile.ID] = true
		} else if err := printUsage(out, profile); err != nil {
			return err
		}
	}
	if jsonOutput {
		// A later check may have switched the shared login. Give
		// automation a consistent view of the batch's final account roles.
		current, err := m.Accounts()
		if err != nil {
			return err
		}
		results := make([]manager.Profile, 0, len(checked))
		for _, profile := range current {
			if checked[profile.ID] {
				results = append(results, profile)
			}
		}
		return json.NewEncoder(out).Encode(struct {
			Accounts []manager.Profile `json:"accounts"`
			Skipped  []skippedCheck    `json:"skipped,omitempty"`
		}{results, skipped})
	}
	return nil
}

// Preserve the distinction between a profile's role and its last health
// check. A locally valid file does not establish provider availability.
func accountLabel(p manager.Profile) string {
	switch {
	case p.RemovedAt != nil:
		return "removed"
	case !p.Enabled:
		return p.Status + " (disabled)"
	case p.Status != "saved":
		return p.Status
	}
	role := "Standby"
	if p.Active {
		role = "Active"
	}
	if p.Live != nil && p.Live.HTTPStatus == 429 {
		label := ui.HealthLabel(p, time.Now())
		if p.Health == "cooldown" {
			role += " (on hold)"
		}
		if label == "HTTP 429" {
			return role + " · HTTP 429, verify usage"
		}
		return role + " (" + label + ") · HTTP 429"
	}
	if p.Health == "cooldown" && p.Live != nil && p.Live.HTTPStatus >= 300 && p.Live.HTTPStatus <= 599 {
		return fmt.Sprintf("%s (on hold) · HTTP %d", role, p.Live.HTTPStatus)
	}
	switch p.Health {
	case "ready", "stale", "depleted", "cooldown":
		return role + " (" + ui.QuotaLabel(p, time.Now()) + ")"
	case "pending":
		return role + " (pending)"
	case "unsupported":
		return role + " (usage unsupported)"
	}

	reason := map[string]string{
		"auth_required":       "re-login required",
		"refresh_needed":      "token refresh needed",
		"refresh_failed":      "token refresh failed",
		"credentials_rotated": "credentials changed during the check",
		"forbidden":           "access denied",
		"rate_limited":        "rate limited",
		"network_error":       "network unavailable",
		"route_error":         "cannot verify relay workspace",
		"unavailable":         "upstream unavailable",
		"invalid_response":    "invalid usage response",
	}[p.Health]
	if reason == "" {
		reason = "check failed"
	}
	if p.Live != nil && p.Live.HTTPStatus >= 300 {
		reason += fmt.Sprintf(" (HTTP %d)", p.Live.HTTPStatus)
	}
	return role + " (error) · " + reason
}

func printUsage(out io.Writer, p manager.Profile) error {
	var buf strings.Builder
	fmt.Fprintf(&buf, "%s\t%s\t%s\n", p.Provider, p.Name, accountLabel(p))
	if live := p.Live; live != nil {
		fmt.Fprintf(&buf, "  Checked %s", usageTime(live.CheckedAt))
		if live.HTTPStatus > 0 && live.HTTPStatus < 300 {
			fmt.Fprintf(&buf, "  HTTP %d", live.HTTPStatus)
		}
		if live.RetryAt != nil {
			fmt.Fprintf(&buf, "  Retry after %s", usageTime(*live.RetryAt))
		}
		if !live.NextCheckAt.IsZero() {
			fmt.Fprintf(&buf, "  Next check due %s", usageTime(live.NextCheckAt))
		}
		buf.WriteByte('\n')
	}
	if q := p.Quota; q != nil {
		label := "Quota"
		if ui.CachedQuota(p) {
			label = "Cached quota"
		}
		fmt.Fprintf(&buf, "  %s from %s", label, usageTime(q.ObservedAt))
		if q.Plan != "" {
			fmt.Fprintf(&buf, "  Plan %s", q.Plan)
		}
		if q.ResetCredits != nil {
			fmt.Fprintf(&buf, "  Reset credits %d", *q.ResetCredits)
		}
		buf.WriteByte('\n')
		for _, w := range q.Windows {
			fmt.Fprintf(&buf, "  %s\t%s\t%s", w.Pool, windowLabel(w), remainingLabel(w.RemainingPercent))
			if w.ResetAt != nil {
				fmt.Fprintf(&buf, "  Resets %s", usageTime(*w.ResetAt))
			}
			buf.WriteByte('\n')
		}
	}
	_, err := io.WriteString(out, buf.String())
	return err
}

func usageTime(value time.Time) string {
	return value.UTC().Format(time.RFC3339)
}

func windowLabel(w manager.QuotaWindow) string {
	if duration := ui.WindowDuration(w.DurationSeconds); duration != "" {
		return duration
	}
	return w.Window
}

func remainingLabel(remaining *float64) string {
	if remaining == nil {
		return "remaining unknown"
	}
	if *remaining > 0 && *remaining < 1 {
		return "<1% remaining"
	}
	value := strconv.FormatFloat(*remaining, 'f', 2, 64)
	return strings.TrimRight(strings.TrimRight(value, "0"), ".") + "% remaining"
}
