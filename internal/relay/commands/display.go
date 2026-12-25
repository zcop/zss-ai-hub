package commands

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

func (h Handler) listProfiles(snapshot manager.DashboardSnapshot) string {
	var lines []string
	now := time.Now()
	for _, p := range snapshot.Profiles {
		if !h.accepts(p) {
			continue
		}
		role := ui.DashboardRole(p, snapshot.EligibleIDs[p.ID])
		markers := ""
		if role == ui.RoleStandby && p.ID == snapshot.CandidateID {
			markers = " [Next]"
		}
		if p.Priority {
			markers += " ★"
		}
		lines = append(lines, fmt.Sprintf("- `%s`%s · %s · %s", p.Name, markers, role, ui.HealthLabel(p, now)))
	}
	if len(lines) == 0 {
		return "No saved " + h.Label + " profiles."
	}
	return h.Label + " profiles\n\n" + strings.Join(lines, "\n")
}

func quotaText(p manager.Profile) string {
	title := fmt.Sprintf("`%s` · %s", p.Name, ui.HealthLabel(p, time.Now()))
	if p.Quota == nil {
		if p.Provider == "antigravity" && (p.Health == "auth_required" || p.Health == "verification_required" || p.Health == "local_error") {
			return title
		}
		return title + "\n\nNo saved quota. Try `//zai usage refresh`."
	}
	label := "Remaining"
	if ui.CachedQuota(p) {
		label = "Cached balance"
	}
	text := fmt.Sprintf("%s\n\n%s at %s", title, label, p.Quota.ObservedAt.UTC().Format("2006-01-02 15:04 UTC"))
	// The default view follows the primary family. Adapters with named
	// groups can report several independent balances in a single response.
	var groups []string
	seen := make(map[string]bool)
	for _, w := range p.Quota.Windows {
		if w.PoolLabel != "" && !seen[w.Pool] {
			seen[w.Pool] = true
			groups = append(groups, "- "+w.PoolLabel+" · "+balance(p.Quota.Windows, w.Pool))
		}
	}
	if len(groups) == 0 {
		return text + " · " + balance(p.Quota.Windows, p.PrimaryFamily())
	}
	return text + "\n\n" + strings.Join(groups, "\n")
}

func balance(windows []manager.QuotaWindow, pool string) string {
	short, weekly := "unknown", "unknown"
	var extra []string
	for _, w := range windows {
		if w.Pool != pool {
			continue
		}
		value := "unknown"
		if w.RemainingPercent != nil {
			value = strconv.FormatFloat(*w.RemainingPercent, 'f', -1, 64) + "%"
		}
		switch w.Window {
		case "short":
			short = value
		case "weekly":
			weekly = value
		default:
			if w.Label != "" {
				extra = append(extra, w.Label+" "+value)
			}
		}
	}
	return strings.Join(append([]string{"5h " + short, "weekly " + weekly}, extra...), " · ")
}
