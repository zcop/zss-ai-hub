// Package desktop presents local ZAI management controls through the
// installed CLI's JSON contract. It does not read the catalog or credentials.
package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"zss.local/zai/internal/manager"
)

type action struct {
	Action          string
	Provider        string
	ID              string
	Name            string
	Service         string
	AutoStart       *bool
	Mode            string
	Strategy        string
	Threshold       *float64
	ReviewThreshold *float64
	Fallback        string
	DaemonPolicy    string
	Quota           string
	ProxyFallback   string
	IntervalSeconds int64
}

var (
	validName = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9_-]{0,63}|[a-z0-9][a-z0-9._+-]{0,63}@[a-z0-9][a-z0-9.-]{0,62})$`)
	validID   = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
)

func startupNotice(ctx context.Context, run func(context.Context, []string) ([]byte, error)) string {
	notice, _ := startupSettings(ctx, run)
	return notice
}

func startupSettings(ctx context.Context, run func(context.Context, []string) ([]byte, error)) (string, providerPaths) {
	var setup struct {
		Initialized bool          `json:"initialized"`
		ShellNotice string        `json:"shell_notice"`
		Paths       providerPaths `json:"provider_paths"`
	}
	result, err := run(ctx, []string{"init"})
	if err != nil || json.Unmarshal(result, &setup) != nil || !setup.Initialized {
		return "Could not verify startup settings. Run zai doctor to check the installation.", nil
	}
	return setup.ShellNotice, setup.Paths
}

// No raw argument arrays, home paths, credentials or command strings may be
// provided by the web view. Profile actions stay bound across renames.
func (a action) arguments() []string {
	// Older desktop clients omit the provider and only manage Codex.
	switch a.Provider {
	case "":
		a.Provider = "codex"
	case "codex", "antigravity":
	default:
		return nil
	}
	ref := "@" + a.ID
	switch a.Action {
	case "snapshot":
		return []string{"accounts", "--dashboard"}
	case "proxy-overview":
		return []string{"proxy", "overview"}
	case "proxy-check":
		if !validName.MatchString(a.Name) {
			return nil
		}
		return []string{"proxy", "check", a.Name}
	case "proxy-check-all":
		return []string{"proxy", "check-all"}
	case "proxy-enable", "proxy-disable":
		if !validName.MatchString(a.Name) {
			return nil
		}
		verb := "enable"
		if a.Action == "proxy-disable" {
			verb = "disable"
		}
		return []string{"proxy", verb, a.Name}
	case "proxy-fallback":
		if a.ProxyFallback != "kill-switch" && a.ProxyFallback != "direct" {
			return nil
		}
		return []string{"switch", "codex", "--policy", "--proxy-fallback", a.ProxyFallback}
	case "start-weekly":
		if a.Provider != "codex" {
			return nil
		}
		return []string{"usage", "codex", "--start-weekly"}
	case "history":
		return []string{"switch", a.Provider, "--history"}
	case "start", "stop":
		if a.Provider != "codex" {
			return nil
		}
		if a.Service == "monitor" || a.Service == "relay" {
			if a.Action == "stop" {
				return []string{"stop", a.Service}
			}
			if a.AutoStart == nil {
				return nil
			}
			expected := "off"
			if *a.AutoStart {
				expected = "on"
			}
			return []string{"start", a.Service, "--if-auto-start=" + expected}
		}
		if a.Service == "both" && a.Action == "start" {
			return []string{"start", "relay", "--monitor"}
		}
	case "startup":
		if a.Provider != "codex" {
			return nil
		}
		if a.Mode == "enable" || a.Mode == "disable" {
			return []string{a.Mode, "auto-start"}
		}
	case "import":
		if a.Provider == "codex" && validName.MatchString(a.Name) {
			return []string{"import", "codex", a.Name}
		}
	case "policy":
		return a.policyArguments()
	}
	if !validID.MatchString(a.ID) {
		return nil
	}
	switch a.Action {
	case "check":
		return []string{"status", a.Provider, "--check", ref}
	case "interval":
		if a.IntervalSeconds < 60 || a.IntervalSeconds > int64((1<<63-1)/time.Second) {
			return nil
		}
		value := strconv.FormatInt(a.IntervalSeconds, 10) + "s"
		if a.IntervalSeconds == 1800 {
			value = "default"
		}
		return []string{"usage", a.Provider, ref, "--interval", value}
	case "next":
		return []string{"switch", a.Provider, "--next", ref}
	case "switch", "enable", "disable":
		return []string{a.Action, a.Provider, ref}
	case "hold":
		return []string{"disable", a.Provider, ref, "--for", "1h"}
	case "clear-hold":
		return []string{"enable", a.Provider, ref, "--clear-hold"}
	case "rename":
		if validName.MatchString(a.Name) {
			return []string{"rename", a.Provider, ref, a.Name}
		}
	}
	return nil
}

// Family and quota controls can be updated independently. Omitted fields
// preserve the latest settings, including changes from another client.
func (a action) policyArguments() []string {
	alternate := "--review-threshold"
	if a.Provider == "antigravity" {
		if a.DaemonPolicy != "" || a.Fallback != "" {
			return nil
		}
		alternate = "--other-threshold"
	}
	args := []string{"switch", a.Provider, "--policy"}
	if a.Mode != "" || a.Strategy != "" || a.Threshold != nil {
		if a.Mode != "auto" && a.Mode != "manual" ||
			a.Strategy != "flat" && a.Strategy != "smart" && a.Strategy != "round-robin" ||
			a.Threshold == nil || !(*a.Threshold >= 0 && *a.Threshold <= 100) {
			return nil
		}
		args = append(args, "--mode", a.Mode, "--strategy", a.Strategy, "--threshold", strconv.FormatFloat(*a.Threshold, 'f', -1, 64))
	}
	if value := a.ReviewThreshold; value != nil {
		if !(*value >= 0 && *value <= 100) {
			return nil
		}
		args = append(args, alternate, strconv.FormatFloat(*value, 'f', -1, 64))
	}
	if a.Fallback != "" {
		switch a.Fallback {
		case "same-family-first", "same-account-first", "strict-family":
			args = append(args, "--fallback", a.Fallback)
		default:
			return nil
		}
	}
	if a.DaemonPolicy != "" {
		if manager.ValidateDaemonPolicy(a.DaemonPolicy) != nil {
			return nil
		}
		args = append(args, "--daemon-policy", a.DaemonPolicy)
	}
	if a.Quota != "" {
		if a.Quota != "on" && a.Quota != "off" {
			return nil
		}
		args = append(args, "--quota", a.Quota)
	}
	if len(args) == 3 {
		return nil
	}
	return args
}

type output struct{ data bytes.Buffer }

func (o *output) Write(p []byte) (int, error) {
	if o.data.Len()+len(p) > 8<<20 {
		return 0, errors.New("CLI output too large")
	}
	return o.data.Write(p)
}

func command(ctx context.Context, executable string, args []string) ([]byte, error) {
	// Weekly starts run one bounded ping and verification per eligible
	// account. A single per-command timeout can interrupt a healthy batch.
	weekly := len(args) == 3 && args[0] == "usage" && args[1] == "codex" && args[2] == "--start-weekly"
	if !weekly {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 100*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, executable, append(args, "--json")...)
	configureCommand(cmd)
	if weekly {
		// Let the manager release the active profile's lease and stop
		// its provider subprocess before the CLI exits.
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}
	cmd.WaitDelay = 2 * time.Second
	var stdout output
	cmd.Stdout = &stdout
	// Never relay provider stderr, terminal prompts or non-JSON output.
	if err := cmd.Run(); err != nil || !json.Valid(stdout.data.Bytes()) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("ZAI command failed")
	}
	return stdout.data.Bytes(), nil
}
