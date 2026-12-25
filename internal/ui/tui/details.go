package tui

import (
	"fmt"
	"regexp"
	"strconv"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

const (
	detailLabelWidth = 15
	checkLabelWidth  = 21
	utcLayout        = "2006-01-02 15:04:05 UTC"
)

func detailRow(label, value string) string {
	return fmt.Sprintf("%-*s%s", detailLabelWidth, label, value)
}

// Leave room for both windows and the age of the reading even in the
// 46-column details dialog. Keep the countdowns below their percentages.
func windowValues(short, weekly string) string {
	return fmt.Sprintf("5h %-5s  week %s", short, weekly)
}

func cachedQuota(p manager.Profile) bool {
	return ui.CachedQuota(p)
}

func checkAge(t, now time.Time) string {
	if t.IsZero() || t.After(now) {
		return "unknown"
	}
	return interval(now.Sub(t)) + " ago"
}

func utcStamp(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	return t.UTC().Format(utcLayout)
}

func quotaSummary(p manager.Profile, now time.Time) (string, string) {
	if p.Quota == nil {
		return "Quota", "No quota reading."
	}
	label := "Quota"
	if cachedQuota(p) {
		label = "Cached quota"
	}
	values := windowValues(percent(window(p, "short").RemainingPercent), percent(window(p, "weekly").RemainingPercent))
	return label, fmt.Sprintf("%-21s%s", values, checkAge(p.Quota.ObservedAt, now))
}

func (d *dashboard) checkSchedule(p manager.Profile, now time.Time) string {
	if !p.Enabled {
		return detailRow("Checks", "disabled")
	}
	if p.CooldownUntil != nil && p.CooldownUntil.After(now) {
		return detailRow("Manager hold", "ends in "+due(p.CooldownUntil, now))
	}
	if p.Live == nil {
		return detailRow("Last attempt", "No usage check yet.")
	}
	age := checkAge(p.Live.CheckedAt, now)
	if d.showSchedule() && !p.Live.NextCheckAt.IsZero() {
		next := "Check due"
		if p.Live.NextCheckAt.After(now) {
			next = "Next due in " + due(&p.Live.NextCheckAt, now)
		}
		age = fmt.Sprintf("%-8s  %s", age, next)
	}
	return detailRow("Last attempt", age)
}

// The narrowest details dialog has 31 cells after the label. Only
// established health codes can contribute text. Provider responses,
// local file paths and account identifiers never enter these messages.
func checkAdvice(p manager.Profile, now time.Time) string {
	switch {
	case !p.Enabled:
		return "Press E to enable this profile."
	case p.Status == "changed":
		return "Restore the original login."
	case p.Status != "saved":
		return "Check storage with zai doctor."
	case p.Provider == agyID && p.Health == "verification_required":
		return "Verify your Google account."
	case p.Provider == agyID && p.Health == "auth_required":
		return "Re-login required. Shift+J."
	case p.Provider == agyID && p.Health == "local_error":
		return "Check AGY install and PATH."
	case p.Live != nil && p.Live.RetryAt != nil && p.Live.RetryAt.After(now):
		return "Provider retry in " + due(p.Live.RetryAt, now)
	}
	if p.NeedsWeeklyStart(now) {
		return "Weekly timer not started. F3 > Start weekly windows."
	}
	if p.Provider == agyID {
		switch p.Health {
		case "forbidden":
			return "Check Google account access."
		case "model_error":
			return "Check the selected AGY model."
		case "request_error":
			return "Review the rejected request."
		case "timeout":
			return "Request timed out. U to check."
		case "capacity":
			return "Model at capacity. Retry later."
		}
	}
	switch p.Health {
	case "auth_required", "refresh_failed":
		return "Re-login required. J to re-login"
	case "refresh_needed":
		return "Press U to refresh the session."
	case "network_error":
		return "Check the network. U to retry."
	case "route_error":
		return "Check relay and Codex version."
	case "proxy_error":
		return "Press P to check proxy routing."
	case "unavailable":
		return "Upstream unavailable. Retry (U)"
	case "forbidden":
		return "Access denied. Check workspace."
	case "invalid_response":
		return "Invalid quota data. U to retry."
	case "unsupported":
		return "No usage data for this login."
	case "depleted", "cooldown", "rate_limited":
		switch ui.HealthLabel(p, now) {
		case "depleted":
			if p.Provider == agyID {
				return "Wait for weekly quota reset."
			}
			return "Weekly quota empty. Wait/refill"
		case "cooldown":
			return "5h quota empty. Wait for reset."
		case "rate limited":
			return "Rate limited. Wait to retry."
		case "overloaded":
			return "Model overloaded. Retry later."
		case "HTTP 429":
			return "HTTP 429. U to verify usage."
		}
		if p.Health == "cooldown" {
			return "Manager hold blocks selection."
		}
		return "Usage blocked. U to recheck."
	case "ready":
		if ui.QuotaLabel(p, now) == "cooldown" {
			return "Quota left in the 5h window."
		}
		return "V quota pools   ! check details"
	case "pending", "stale", "credentials_rotated":
		return "Press U for a new usage check."
	default:
		return "Check failed. Press U to retry."
	}
}

func (d *dashboard) detailLines(p manager.Profile, now time.Time, page, width int) []string {
	var lines []string
	short, week := window(p, "short"), window(p, "weekly")
	switch {
	case p.Provider == agyID && page != 2 && p.Quota == nil:
		lines = []string{
			detailRow("Provider", "Google Antigravity"),
			detailRow("Local check", utcStamp(&p.CheckedAt)),
			d.checkSchedule(p, now),
			detailRow("Advice", checkAdvice(p, now)),
		}
	case page == 1:
		lines = []string{
			detailRow(quotaSummary(p, now)),
			detailRow("5h reset", utcStamp(short.ResetAt)),
			detailRow("Weekly reset", utcStamp(week.ResetAt)),
			quotaMetadata(p),
		}
	case page == 2:
		method := map[string]string{"chatgpt": "ChatGPT", "apikey": "API key", "google_oauth": "Google"}[p.AuthMode]
		if method == "" || p.Status != "saved" {
			method = "unknown"
		}
		status := map[string]string{
			"saved": "saved", "missing": "missing", "invalid": "invalid", "unreadable": "unreadable",
			"changed": "identity changed", "storage_error": "storage error",
		}[p.Status]
		if status == "" {
			status = "unknown"
		}
		lines = []string{
			detailRow("Credentials", fmt.Sprintf("%-8s  Login %s", status, method)),
			detailRow("Local check", utcStamp(&p.CheckedAt)),
			detailRow("Token refresh", utcStamp(p.LastTokenRefresh)),
			detailRow("Token expiry", utcStamp(p.ExpiresAt)),
		}
	default:
		weeklyReset := resetCountdown(week.ResetAt, now)
		if p.NeedsWeeklyStart(now) {
			weeklyReset = "start"
		}
		lines = []string{
			d.checkSchedule(p, now),
			detailRow(quotaSummary(p, now)),
			detailRow("Reset", windowValues(resetCountdown(short.ResetAt, now), weeklyReset)),
			detailRow("Advice", checkAdvice(p, now)),
		}
	}
	for i := range lines {
		lines[i] = clipped(lines[i], max(1, width))
	}
	return lines
}

func (d *dashboard) checkLines(p manager.Profile, now time.Time, width int) []string {
	var lines []string
	add := func(label, value string) {
		for _, line := range wrapped([]string{value}, max(1, width-checkLabelWidth)) {
			lines = append(lines, fmt.Sprintf("%-*s%s", checkLabelWidth, label, line))
			label = ""
		}
	}
	add("Advice", checkAdvice(p, now))
	if l := p.Live; l != nil {
		attempt := utcStamp(&l.CheckedAt)
		if l.HTTPStatus >= 100 && l.HTTPStatus <= 599 {
			attempt += fmt.Sprintf("  HTTP %d", l.HTTPStatus)
		}
		add("Last usage attempt", attempt)
		if l.LimitResetAt != nil && l.HTTPStatus == 429 {
			add("Reported reset", utcStamp(l.LimitResetAt))
		}
		add("Failures in a row", strconv.Itoa(l.ConsecutiveFailures))
		if l.RetryAt != nil {
			add("Retry after", utcStamp(l.RetryAt))
		}
		if d.showSchedule() && !l.NextCheckAt.IsZero() && p.Enabled {
			add("Next check due", utcStamp(&l.NextCheckAt))
		}
	} else {
		add("Last usage attempt", "No usage check yet.")
	}
	add("Check interval", ui.CheckInterval(p.RefreshInterval()))
	if outcome := p.Relay; outcome != nil {
		detail := quotaIdentifier(outcome.Health)
		if outcome.HTTPStatus > 0 {
			detail = fmt.Sprintf("HTTP %d", outcome.HTTPStatus)
		}
		if outcome.Health == manager.RelayQuotaExhausted {
			detail = "Quota exhausted"
			if outcome.HTTPStatus > 0 {
				detail += fmt.Sprintf(" (HTTP %d)", outcome.HTTPStatus)
			}
		}
		add("Last relay outcome", utcStamp(&outcome.CheckedAt)+"  "+detail)
	}
	if p.Quota != nil {
		add("Last quota reading", utcStamp(&p.Quota.ObservedAt))
	}
	if p.CooldownUntil != nil && p.CooldownUntil.After(now) {
		add("Manager hold ends", utcStamp(p.CooldownUntil))
	}
	families := []string{"codex", "review"}
	if p.Provider == agyID {
		families = []string{"gemini", "other"}
		add("Quota family", agyFamilyLabel(p.PrimaryFamily()))
	}
	for _, family := range families {
		if until := p.FamilyHolds[family]; until.After(now) {
			if p.Provider == agyID {
				family = agyFamilyLabel(family)
			}
			add(family+" hold ends", utcStamp(&until))
		}
	}
	add(quotaSummary(p, now))
	return lines
}

var quotaLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func quotaIdentifier(value string) string {
	if !quotaLabel.MatchString(value) {
		return "-"
	}
	return value
}

func quotaMetadata(p manager.Profile) string {
	if p.Provider == agyID {
		return detailRow("Quota family", agyFamilyLabel(p.PrimaryFamily()))
	}
	q := p.Quota
	if q == nil {
		return ""
	}
	credits := "-"
	if q.ResetCredits != nil {
		credits = strconv.Itoa(*q.ResetCredits)
	}
	return detailRow("Reset credits", fmt.Sprintf("%-8s  Plan %s", credits, quotaIdentifier(q.Plan)))
}

func poolLines(p manager.Profile, now time.Time, width int) []string {
	q := p.Quota
	lines := []string{detailRow(quotaSummary(p, now))}
	if q == nil {
		return append(lines, detailRow("Advice", checkAdvice(p, now)))
	}
	lines = append(lines, quotaMetadata(p))
	if len(q.Windows) == 0 {
		return append(lines, "No quota windows reported.")
	}
	labels := make([]string, len(q.Windows))
	labelWidth := 0
	for i, w := range q.Windows {
		label := quotaIdentifier(w.Pool) + " / " + quotaIdentifier(w.Window)
		if p.Provider == agyID {
			pool := agyFamilyLabel(w.Pool)
			if w.PoolLabel != "" {
				pool = clean(w.PoolLabel)
			}
			label = pool + " / " + clean(w.Window)
		}
		if duration := ui.WindowDuration(w.DurationSeconds); duration != "" {
			label += " (" + duration + ")"
		}
		labels[i] = label
		labelWidth = max(labelWidth, len(label)+2)
	}
	// When a full row won't fit, put the reset timestamp below the balance
	// for every window, including those with a missing reset time.
	labelWidth = min(labelWidth, max(1, width-len(utcLayout)))
	compact := labelWidth+len("unknown left  Reset ")+len(utcLayout) > width
	lines = append(lines, "")
	for i, w := range q.Windows {
		remaining := "unknown"
		if w.RemainingPercent != nil {
			remaining = percent(w.RemainingPercent)
		}
		label := labels[i]
		if len(label)+2 > labelWidth {
			lines = append(lines, label)
			label = "  Balance"
		}
		balance := fmt.Sprintf("%-*s%s left", labelWidth, label, remaining)
		if compact {
			lines = append(lines, balance, fmt.Sprintf("%-*s%s", labelWidth, "  Reset", utcStamp(w.ResetAt)))
		} else {
			lines = append(lines, fmt.Sprintf("%-*s  Reset %s", labelWidth+len("unknown left"), balance, utcStamp(w.ResetAt)))
		}
	}
	return lines
}
