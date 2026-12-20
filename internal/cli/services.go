package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"

	"zss.local/zai/internal/services"
)

func autoStartCommand(ctx context.Context, command string, args []string, out io.Writer, asJSON bool) error {
	if len(args) != 0 {
		return errors.New("usage: zai enable|disable|status auto-start [--json]")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return errors.New("automatic service startup requires Linux or macOS")
	}
	m, err := codexManager()
	if err != nil {
		return err
	}
	defer m.Close()
	enabled := command == "enable"
	if command == "status" {
		enabled, err = m.AutoStart(ctx)
	} else {
		err = m.SetAutoStart(ctx, enabled)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			AutoStart bool `json:"auto_start"`
		}{enabled})
	}
	message := "Automatic startup off. Start services individually when needed."
	if enabled {
		message = "Automatic startup on. Opening the dashboard or starting either service starts both."
	}
	_, err = fmt.Fprintln(out, message)
	return err
}

func startServices(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	usage := errors.New("usage: zai start monitor [--watch] or zai start relay [--monitor], optionally with --json")
	if len(args) == 0 || args[0] != "monitor" && args[0] != "relay" {
		return usage
	}
	target := args[0]
	var opts services.Options
	for _, arg := range args[1:] {
		switch {
		case arg == "--watch" && target == "monitor" && !opts.Watch:
			opts.Watch = true
		case arg == "--monitor" && target == "relay" && opts.ExpectedAutoStart == nil:
			target = "both"
		case (arg == "--if-auto-start=on" || arg == "--if-auto-start=off") && target != "both" && opts.ExpectedAutoStart == nil:
			expected := arg == "--if-auto-start=on"
			opts.ExpectedAutoStart = &expected
		default:
			return usage
		}
	}
	m, err := codexManager()
	if err != nil {
		return err
	}
	defer m.Close()
	state, err := services.Start(ctx, m, target, opts)
	if err != nil && (!asJSON || state.Relay.Status == "" && state.Monitor.Status == "") {
		return err
	}
	if err == nil && args[0] == "relay" && state.Relay.Status == "running" && !state.Relay.Proxy {
		if notice := setupShellOnStart(ctx, m); notice != "" {
			if asJSON {
				return json.NewEncoder(out).Encode(struct {
					services.State
					ShellNotice string `json:"shell_notice"`
				}{state, notice})
			}
			if _, err := fmt.Fprintln(out, notice); err != nil {
				return err
			}
		}
	}
	// Report workers that did start even on a partial failure. Keep the
	// nonzero exit status so automation can retry the missing service.
	return errors.Join(err, writeServices(out, state, asJSON))
}

// Report only the requested services. A joint start reports both results,
// keeping the single-service JSON fields stable for callers.
func writeServices(out io.Writer, state services.State, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(state)
	}
	r, m := state.Relay, state.Monitor
	if r.Status != "" {
		name := "HTTPS relay"
		if r.Temporary {
			name = "Temporary HTTPS relay"
		}
		if r.Proxy {
			name = "Linked HTTP proxy"
		}
		if _, err := fmt.Fprintf(out, "%s %s, %d attached clients, %d active requests\n", name, r.Status, r.Clients, r.ActiveRequests); err != nil {
			return err
		}
	}
	if m.Status == "" {
		return nil
	}
	name := "Usage monitor"
	if m.Foreground {
		name = "Foreground usage monitor"
	}
	_, err := fmt.Fprintf(out, "%s %s\n", name, m.Status)
	if err == nil && m.Watch {
		_, err = fmt.Fprintln(out, "Quota log watch enabled")
	}
	if err == nil && m.LastError != "" {
		_, err = fmt.Fprintln(out, m.LastError)
	}
	return err
}
