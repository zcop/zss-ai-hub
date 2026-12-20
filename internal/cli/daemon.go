package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
)

type daemonResult struct {
	manager.DaemonStatus
	Profile string `json:"profile,omitempty"`
}

func daemonCommand(ctx context.Context, command string, args []string, out io.Writer) error {
	args, jsonOutput := splitJSON(args)
	usage := errors.New("use zai status daemon [profile] [--threads] [--json] or zai start|stop|restart daemon [profile] [--json]. Stop and restart accept --force")
	if len(args) < 1 || args[0] != "daemon" {
		return usage
	}
	var threads, force bool
	var result daemonResult
	for _, arg := range args[1:] {
		switch {
		case arg == "--threads" && command == "status" && !threads:
			threads = true
		case arg == "--force" && (command == "stop" || command == "restart") && !force:
			force = true
		case arg != "" && !strings.HasPrefix(arg, "-") && result.Profile == "":
			result.Profile = arg
		default:
			return usage
		}
	}
	var err error
	switch command {
	case "status":
		root, locateErr := managerRoot()
		if locateErr != nil {
			return errors.New("cannot locate the manager directory")
		}
		result.DaemonStatus, err = manager.ReadDaemon(ctx, root, codex.Adapter{}, result.Profile, threads)
		if err == nil {
			switch result.Status {
			case "unknown":
				if threads {
					err = errors.New("cannot verify the Codex daemon thread counts, check the selected home")
				} else {
					err = errors.New("cannot verify the Codex daemon, check the selected home")
				}
			case "unsupported":
				err = errors.New("daemon inspection is unsupported on this platform")
			}
		}
	case "start", "stop", "restart":
		m, openErr := codexManager()
		if openErr != nil {
			return openErr
		}
		defer m.Close()
		if force {
			result.Status, err = m.ForceControlDaemon(ctx, command, result.Profile)
		} else {
			result.Status, err = m.ControlDaemon(ctx, command, result.Profile)
		}
	default:
		return errors.New("invalid daemon command")
	}
	if err != nil && result.Status == "" {
		return err
	}
	if jsonOutput {
		return errors.Join(err, json.NewEncoder(out).Encode(struct {
			Daemon daemonResult `json:"daemon"`
		}{result}))
	}
	if err != nil {
		return err
	}
	target := result.Profile
	if target == "" {
		target = "shared home"
	}
	if _, err := fmt.Fprintf(out, "Codex daemon %s (%s)\n", result.Status, target); err != nil {
		return err
	}
	if counts := result.Threads; counts != nil {
		_, err = fmt.Fprintf(out, "Threads\t%d loaded\t%d active\t%d waiting\n", counts.Loaded, counts.Active, counts.Waiting)
	}
	return err
}
