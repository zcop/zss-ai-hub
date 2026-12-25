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
)

func (c quotaCommands) switchNextCommand(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	families := c.adapter.Families()
	usage := errors.New("usage: zai switch codex --next [@id] [--family codex|review] [--force] [--json]")
	agy := c.name() == "agy"
	if agy {
		usage = errors.New("unsupported Antigravity options, use zai switch agy --next [@id] [--family gemini|other] [--json]")
	}
	var expectedID, family string
	var options manager.SwitchOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == "--family" && family == "" && len(args) > 0:
			family = args[0]
			args = args[1:]
			if family != families.Primary && family != families.Alternate {
				return usage
			}
		case arg == "--force" && !agy && !options.RestartDaemon:
			options.RestartDaemon = true
		case strings.HasPrefix(arg, "@") && expectedID == "":
			expectedID = strings.TrimPrefix(arg, "@")
			if expectedID == "" {
				return manager.ErrCandidateChanged
			}
		default:
			return usage
		}
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	var account manager.Profile
	if family == "" {
		account, err = m.SwitchStandby(ctx, expectedID, options)
	} else {
		account, err = m.SwitchStandbyForFamily(ctx, family, expectedID, options)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeAccount(out, account)
	}
	if agy {
		_, err = fmt.Fprintf(out, "%s\t%s\t%s\n", account.Provider, account.Name, accountLabel(account))
	} else {
		_, err = fmt.Fprintf(out, "Activated Codex profile %s\n", account.Name)
	}
	return err
}

func (c quotaCommands) switchPolicy(ctx context.Context, args []string, out io.Writer, jsonOutput bool) error {
	usage := errors.New("invalid switch policy options, run zai --help for supported values")
	agy := c.name() == "agy"
	alternate := "--" + c.adapter.Families().Alternate + "-threshold"
	var options manager.PolicyOptions
	seen := make(map[string]bool)
	for len(args) != 0 {
		key, value, inline := strings.Cut(args[0], "=")
		args = args[1:]
		if !inline && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		if value == "" || seen[key] {
			return usage
		}
		seen[key] = true
		switch key {
		case "--proxy-failover", "--proxy-fallback", "--daemon-policy":
			if c.adapter.ID() != "codex" {
				return usage
			}
		}
		switch key {
		case "--mode":
			options.Mode = value
		case "--strategy":
			options.Strategy = value
		case "--fallback":
			options.FamilyFallback = value
		case "--proxy-failover":
			options.ProxyFailover = value
		case "--proxy-fallback":
			options.ProxyFallback = value
		case "--daemon-policy":
			options.DaemonPolicy = value
		case "--threshold", alternate, "--pool-threshold":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return usage
			}
			switch key {
			case "--threshold":
				options.Threshold = &n
			case alternate:
				options.AlternateThreshold = &n
			case "--pool-threshold":
				options.PoolThreshold = &n
			}
		case "--failures", "--max-age":
			n, err := strconv.Atoi(value)
			if err != nil {
				return usage
			}
			if key == "--failures" {
				options.FailureThreshold = &n
			} else {
				options.MaxAgeSeconds = &n
			}
		case "--invalid-auth", "--quota":
			if value != "on" && value != "off" {
				return usage
			}
			if key == "--quota" {
				paused := value == "off"
				options.QuotaPaused = &paused
			} else {
				enabled := value == "on"
				options.InvalidAuth = &enabled
			}
		case "--pools":
			var pools []string
			if value != "none" {
				pools = strings.Split(value, ",")
			}
			options.Pools = &pools
		case "--match":
			options.Match = value
		default:
			return usage
		}
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	var p manager.SwitchPolicy
	if len(seen) == 0 {
		p, err = m.Policy()
	} else {
		p, err = m.UpdatePolicyOptions(ctx, options)
	}
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(struct {
			Policy manager.SwitchPolicy `json:"policy"`
		}{p})
	}
	if agy {
		return writeAGYPolicy(out, p)
	}
	return writePolicy(out, p)
}

func writeAGYPolicy(out io.Writer, p manager.SwitchPolicy) error {
	_, err := fmt.Fprintf(out, "AGY mode %s\tStrategy %s (%s)\tQuota switching %s\n"+
		"Gemini %g%%\tClaude/GPT %g%%\tFamily fallback %s\nFailure threshold %d (0 disables)\tSwitch on login or verification errors %t\n",
		p.Mode, p.Strategy, strategyDescription(p.Strategy), quotaState(p),
		p.Threshold, p.AlternateThreshold, p.FamilyFallback, p.FailureThreshold, p.InvalidAuth)
	if err != nil {
		return err
	}
	if err := writePoolPolicy(out, p); err != nil {
		return err
	}
	rule := "Use the selected family's threshold for 5h and weekly quota."
	switch {
	case p.Pools == "":
		if p.Threshold == 0 || p.AlternateThreshold == 0 {
			rule += " A 0% threshold requires a confirmed quota rejection."
		}
	case p.PoolThreshold == 0:
		rule = "At 0%, only a confirmed quota rejection triggers quota failover."
	case !strings.Contains(p.Pools, ","):
		rule = "Only the selected pool's 5h or weekly balance triggers a threshold switch."
	case p.Match == "all":
		rule = "Switch when every selected pool is low."
	default:
		rule = "Switch when any selected pool is low. The standby needs all selected pools ready."
	}
	_, err = fmt.Fprintln(out, rule)
	return err
}

func writePolicy(out io.Writer, p manager.SwitchPolicy) error {
	_, err := fmt.Fprintf(out, "Mode %s\tStrategy %s (%s)\tQuota switching %s\tDaemon policy %s\n", p.Mode, p.Strategy, strategyDescription(p.Strategy), quotaState(p), p.DaemonPolicy)
	if err == nil {
		_, err = fmt.Fprintf(out, "Codex 5h %g%%\tReview 5h %g%%\tFamily fallback %s\n", p.Threshold, p.AlternateThreshold, p.FamilyFallback)
	}
	if err == nil {
		_, err = fmt.Fprintf(out, "Failure threshold %d (0 disables)\tInvalid auth %t\tProxy failover %s\tProxy fallback %s\n", p.FailureThreshold, p.InvalidAuth, p.ProxyFailover, p.ProxyFallback)
	}
	if err != nil {
		return err
	}
	return writePoolPolicy(out, p)
}

func writePoolPolicy(out io.Writer, p manager.SwitchPolicy) error {
	if p.Pools == "" {
		return nil
	}
	_, err := fmt.Fprintf(out, "Pools %s\tMatch %s\tThreshold %g%%\tMax age %ds\n", p.Pools, p.Match, p.PoolThreshold, p.MaxAgeSeconds)
	return err
}

func strategyDescription(strategy string) string {
	switch strategy {
	case "flat":
		return "sequential profile list"
	case "smart":
		return "equalize weekly quota"
	case "round-robin":
		return "legacy flat alias"
	default:
		return "unknown"
	}
}

func quotaState(p manager.SwitchPolicy) string {
	if p.QuotaPaused {
		return "paused"
	}
	return "enabled"
}

func (c quotaCommands) switchHistory(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	limit := 50
	if len(args) != 0 {
		usage := fmt.Errorf("usage: zai switch %s --history [--limit 1..1000] [--json]", c.name())
		if len(args) != 2 || args[0] != "--limit" {
			return usage
		}
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 || n > 1000 {
			return usage
		}
		limit = n
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	return writeSwitchHistory(ctx, m, limit, out, asJSON)
}

func writeSwitchHistory(ctx context.Context, m *manager.Manager, limit int, out io.Writer, jsonOutput bool) error {
	events, err := m.LimitedSwitchHistory(ctx, limit)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(struct {
			History []manager.SwitchEvent `json:"history"`
		}{events})
	}
	for _, event := range events {
		from, to := event.NamesAtSwitch()
		if _, err := fmt.Fprintf(out, "%s\t%s -> %s\t%s\n", event.At.UTC().Format(time.RFC3339), displayName(from), displayName(to), event.Reason); err != nil {
			return err
		}
	}
	return nil
}

func switchPreview(ctx context.Context, m *manager.Manager, name string, out io.Writer, jsonOutput bool) error {
	p, err := m.PreviewSwitch(ctx)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(struct {
			Preview manager.SwitchPreview `json:"preview"`
		}{p})
	}
	if name == "agy" {
		_, err = fmt.Fprintf(out, "AGY active %s\tFamily %s\tNext %s\n%s\n",
			displayName(p.Active), displayName(p.Family), displayName(p.Candidate), switchExplanation(p.Reason, name))
		return err
	}
	_, err = fmt.Fprintf(out, "Cached selection\tActive %s\tNext %s\n%s\n",
		displayName(p.Active), displayName(p.Candidate), switchExplanation(p.Reason, name))
	return err
}

func switchExplanation(reason, name string) string {
	if name == "agy" {
		switch reason {
		case "no_quota_trigger":
			return "No automatic switch condition is met."
		case "family_unselected":
			return "The reported family is outside the selected quota pools."
		case "auth_required":
			return "Auto mode would switch because the active profile needs re-login."
		case "verification_required":
			return "Auto mode would switch because Google requires account verification."
		}
	}
	return map[string]string{
		"no_default":          "Activate a profile with zai switch " + name + " <profile>.",
		"manual_mode":         "Manual mode keeps the current profile.",
		"observation_changed": "Profile evidence changed. Check usage again.",
		"switch_blocked":      "The working login could not be switched safely.",
		"daemon_busy":         "Finish active Codex turns before switching.",
		"daemon_must_stop":    "Stop the Codex daemon or change the daemon policy before switching.",
		"activation_required": "Activate a profile once before automatic switching.",
		"worker_busy":         "Wait for active worker turns to finish before switching.",
		"check_running":       "A check is in progress.",
		"quota_paused":        "Quota switching is paused. Configured health triggers still apply.",
		"no_quota_trigger":    "No current evidence of low quota.",
		"no_standby":          "No eligible standby. Run zai usage " + name + ".",
		"quota":               "Auto mode would switch due to low quota.",
		"worker_quota":        "AGY rejected a request and a fresh check confirmed an empty quota.",
		"pool_quota":          "Auto mode would switch due to a named quota pool.",
		"auth_required":       "Auto mode would switch due to a sign-in failure.",
		"refresh_failures":    "Auto mode would switch because the failure threshold was reached.",
	}[reason]
}

func displayName(name string) string {
	if name == "" {
		return "-"
	}
	return name
}
