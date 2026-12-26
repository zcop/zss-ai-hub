package desktop

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type nativeWindowSnapshot struct {
	Accounts        []nativeAccount `json:"accounts"`
	MonitorStatus   string          `json:"monitor_status"`
	MonitorError    string          `json:"monitor_error"`
	RelayStatus     string          `json:"relay_status"`
	RelayClients    int             `json:"relay_clients"`
	SwitchSupported bool            `json:"switch_supported"`
	RelayRequests   int             `json:"relay_requests"`
}

type nativeProxySnapshot struct {
	Endpoints []nativeProxyEndpoint `json:"endpoints"`
	Profiles  []nativeProxyProfile  `json:"profiles"`
	Default   string                `json:"default"`
	Policy    nativeProxyPolicy     `json:"policy"`
}

type nativeProxyEndpoint struct {
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	IP             string     `json:"ip"`
	Pool           string     `json:"pool"`
	Seats          int        `json:"seats"`
	MaxConcurrent  int        `json:"max_concurrent"`
	Members        int        `json:"members"`
	Enabled        bool       `json:"enabled"`
	Available      bool       `json:"available"`
	Status         string     `json:"status"`
	RetryAt        *time.Time `json:"retry_at"`
	HasCredentials bool       `json:"has_credentials"`
}

type nativeProxyProfile struct {
	ID             string `json:"id"`
	Profile        string `json:"profile"`
	Mode           string `json:"mode"`
	Proxy          string `json:"proxy"`
	Available      bool   `json:"available"`
	DirectFallback bool   `json:"direct_fallback"`
	Active         bool   `json:"active"`
	Enabled        bool   `json:"enabled"`
}

type nativeProxyPolicy struct {
	ProxyFailover string `json:"proxy_failover"`
	ProxyFallback string `json:"proxy_fallback"`
}

type nativeAccount struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Provider      string       `json:"provider"`
	QuotaFamily   string       `json:"quota_family"`
	CooldownUntil *time.Time   `json:"cooldown_until"`
	Role          string       `json:"role"`
	Label         string       `json:"label"`
	Health        string       `json:"health"`
	Enabled       bool         `json:"enabled"`
	Priority      bool         `json:"priority"`
	Active        bool         `json:"active"`
	Next          bool         `json:"next"`
	Eligible      bool         `json:"eligible"`
	Cached        bool         `json:"cached"`
	Live          *nativeLive  `json:"live"`
	Quota         *nativeQuota `json:"quota"`
}

type nativeLive struct {
	CheckedAt time.Time `json:"checked_at"`
}

type nativeQuota struct {
	Plan         string         `json:"plan"`
	ResetCredits *int           `json:"reset_credits"`
	Windows      []nativeWindow `json:"windows"`
}

type nativeWindow struct {
	Pool             string     `json:"pool"`
	Window           string     `json:"window"`
	RemainingPercent *float64   `json:"remaining_percent"`
	ResetAt          *time.Time `json:"reset_at"`
}

// Only show the selected quota family. The CLI may also return balances
// for alternate pools with the same window names.
func (p nativeAccount) readings() (short, weekly nativeWindow) {
	if p.Cached || p.Quota == nil {
		return
	}
	family := p.QuotaFamily
	if family == "" {
		switch p.Provider {
		case "codex":
			family = "codex"
		case "antigravity":
			family = "gemini"
		default:
			return
		}
	}
	for _, w := range p.Quota.Windows {
		if w.Pool != family {
			continue
		}
		switch w.Window {
		case "short":
			short = w
		case "weekly":
			weekly = w
		}
	}
	return
}

func (s nativeWindowSnapshot) nextFor(provider string) *nativeAccount {
	if provider != "antigravity" && (provider != "codex" || !s.SwitchSupported) {
		return nil
	}
	for i := range s.Accounts {
		p := &s.Accounts[i]
		if p.Provider == provider && p.Next && p.Eligible && p.Enabled && !p.Active {
			return p
		}
	}
	return nil
}

type providerSummary struct {
	provider, active, next string
	standby, problems      int
}

func (s nativeWindowSnapshot) summaries() []providerSummary {
	var summaries []providerSummary
	byProvider := make(map[string]int)
	for _, p := range s.Accounts {
		index, ok := byProvider[p.Provider]
		if !ok {
			index = len(summaries)
			byProvider[p.Provider] = index
			summaries = append(summaries, providerSummary{provider: p.Provider, active: "None", next: "None"})
		}
		summary := &summaries[index]
		if p.Active {
			summary.active = p.Name
		}
		if p.Next {
			summary.next = p.Name
		}
		if p.Eligible {
			summary.standby++
		}
		if p.problem() {
			summary.problems++
		}
	}
	return summaries
}

func nativeTitle(s string) string {
	if s == "" {
		return "Unknown"
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

func (p nativeAccount) problem() bool {
	switch p.Label {
	case "", "ready", "pending", "cooldown", "depleted", "stale", "refresh needed", "unsupported", "disabled":
		return false
	}
	return p.Enabled
}

func (p nativeAccount) healthLabel(now time.Time) string {
	if !p.Enabled {
		return "Disabled"
	}
	if p.CooldownUntil != nil && p.CooldownUntil.After(now) && p.Label != "depleted" && p.Label != "cooldown" && !p.problem() {
		return "On hold"
	}
	return nativeTitle(p.Label)
}

func (p nativeAccount) roleLabel() string {
	switch {
	case p.Active:
		return "Active"
	case !p.Enabled:
		return "—"
	case p.Role == "":
		return "—"
	}
	return p.Role
}

func (p nativeAccount) checked(now time.Time) string {
	if !p.Enabled || p.Live == nil || p.Live.CheckedAt.IsZero() {
		return "—"
	}
	age := now.Sub(p.Live.CheckedAt)
	if age < time.Minute {
		return "Now"
	}
	return nativeDuration(age.Truncate(time.Minute))
}

func (w nativeWindow) reset(now time.Time) string {
	if w.ResetAt == nil || w.ResetAt.IsZero() {
		return "—"
	}
	left := w.ResetAt.Sub(now)
	if left <= 0 {
		return "Due"
	}
	return nativeDuration(left)
}

func nativeDuration(d time.Duration) string {
	minutes := int((d-1)/time.Minute) + 1
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
}

func (w nativeWindow) percent() string {
	if w.RemainingPercent == nil {
		return "—"
	}
	n := *w.RemainingPercent
	switch {
	case !(n >= 0 && n <= 100):
		return "—"
	case n > 0 && n < 1:
		return "<1%"
	case n > 99 && n < 100:
		return ">99%"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", n), ".0") + "%"
}
