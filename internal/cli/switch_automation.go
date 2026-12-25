package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
)

func (c codexCommands) switchPreset(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	usage := errors.New("usage: zai switch codex --preset manual|balanced|aggressive|custom [--apply] [--json]")
	if len(args) < 1 {
		return usage
	}
	if err := manager.ValidatePreset(args[0]); err != nil {
		return err
	}
	apply := false
	var options manager.PresetOptions
	for remaining := args[1:]; len(remaining) > 0; remaining = remaining[1:] {
		switch {
		case remaining[0] == "--apply" && !apply:
			apply = true
		case args[0] == "custom" && remaining[0] == "--threshold" && len(remaining) > 1 && options.Threshold == nil:
			threshold, err := strconv.ParseFloat(remaining[1], 64)
			if err != nil || !(threshold >= 0 && threshold <= 100) {
				return errors.New("threshold must be a percentage from 0 to 100")
			}
			options.Threshold = &threshold
			remaining = remaining[1:]
		case args[0] == "custom" && remaining[0] == "--daemon-policy" && len(remaining) > 1 && options.DaemonPolicy == "":
			if err := manager.ValidateDaemonPolicy(remaining[1]); err != nil {
				return err
			}
			options.DaemonPolicy = remaining[1]
			remaining = remaining[1:]
		default:
			return usage
		}
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	// A preview must not initialize, migrate or recover a catalog.
	open := manager.PreviewCatalog
	if apply {
		open = manager.New
	}
	m, err := open(root, c.adapter)
	if err != nil {
		return err
	}
	defer m.Close()
	report, err := m.ConfigurePresetWithOptions(ctx, args[0], apply, options)
	if err != nil {
		return err
	}
	const blocked = "Automatic switching needs at least two enabled profiles."
	if asJSON {
		err = json.NewEncoder(out).Encode(report)
	} else {
		if report.Applied {
			fmt.Fprintf(out, "Applied %s preset.\n", report.Preset)
		} else {
			fmt.Fprintf(out, "Preview of %s preset.\n", report.Preset)
		}
		if err := writePolicy(out, report.Policy); err != nil {
			return err
		}
		for _, warning := range report.Warnings {
			fmt.Fprintln(out, warning)
		}
		if report.Policy.Mode == "auto" {
			fmt.Fprintln(out, "Automatic switching can share conversation history with the next workspace. Use only trusted profiles.")
			fmt.Fprintln(out, "Activate a profile and check usage to begin. Service settings stay unchanged.")
		}
		if !apply {
			if report.BlockedReason != "" {
				fmt.Fprintln(out, blocked)
			} else {
				fmt.Fprintf(out, "To save, run zai switch codex --preset %s", report.Preset)
				if options.Threshold != nil {
					fmt.Fprintf(out, " --threshold %g", *options.Threshold)
				}
				if options.DaemonPolicy != "" {
					fmt.Fprintf(out, " --daemon-policy %s", options.DaemonPolicy)
				}
				fmt.Fprintln(out, " --apply")
			}
		}
	}
	if err == nil && apply && report.BlockedReason != "" {
		return errors.New(blocked)
	}
	return err
}

func switchEvaluate(ctx context.Context, m *manager.Manager, name string, options manager.SwitchOptions, out io.Writer, asJSON bool) error {
	result, err := m.EvaluateSwitchWithOptions(ctx, options)
	if err != nil && !errors.Is(err, manager.ErrSwitchBlocked) && !errors.Is(err, manager.ErrSwitchRestartFailed) && !errors.Is(err, provider.ErrWorkerBusy) {
		return err
	}
	var writeErr error
	if asJSON {
		writeErr = json.NewEncoder(out).Encode(struct {
			Evaluation manager.SwitchEvaluation `json:"evaluation"`
		}{result})
	} else if result.Switched {
		_, writeErr = fmt.Fprintf(out, "Switched %s to %s (%s).\n", result.Previous, result.Active, result.Reason)
	} else {
		_, writeErr = fmt.Fprintf(out, "Active %s\t%s\n", displayName(result.Active), switchExplanation(result.Reason, name))
	}
	return errors.Join(err, writeErr)
}
