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

func (c quotaCommands) recordUsage(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	usage := fmt.Errorf("usage: zai usage %s <profile|@id> --record --short-status known|unknown, --short-remaining <percent>, --short-reset <RFC3339|none>, or equivalent --weekly-* options", c.name())
	if len(args) < 4 || len(args)%2 != 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return usage
	}
	short, weekly := manager.ExternalWindowUpdate{}, manager.ExternalWindowUpdate{}
	seen := make(map[string]bool, 6)
	for i := 2; i < len(args); i += 2 {
		key, value := args[i], args[i+1]
		if value == "" || seen[key] {
			return usage
		}
		seen[key] = true
		field, ok := strings.CutPrefix(key, "--short-")
		update := &short
		if !ok {
			field, ok = strings.CutPrefix(key, "--weekly-")
			update = &weekly
		}
		if !ok {
			return usage
		}
		switch field {
		case "status":
			if value != "known" && value != "unknown" {
				return errors.New("external usage status must be known or unknown")
			}
			update.Status = value
		case "remaining":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || !(n >= 0 && n <= 100) {
				return errors.New("external remaining balance must be a percentage from 0 to 100")
			}
			update.RemainingPercent = &n
		case "reset":
			var reset time.Time
			if value != "none" {
				var err error
				reset, err = time.Parse(time.RFC3339Nano, value)
				if err != nil {
					return errors.New("use an RFC3339 reset time with a time zone, or none")
				}
			}
			update.ResetAt = &reset
		default:
			return usage
		}
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	report, err := m.RecordExternalUsage(ctx, args[0], short, weekly)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(report)
	}
	if _, err := fmt.Fprintf(out, "Recorded external usage for %s.\n", report.Account.Name); err != nil {
		return err
	}
	return printExternalUsage(out, report.ExternalUsage)
}

func printExternalUsage(out io.Writer, usage *manager.ExternalUsage) error {
	if usage == nil {
		return nil
	}
	for _, window := range []struct {
		name string
		info *manager.ExternalWindow
	}{{"5h", usage.Short}, {"Weekly", usage.Weekly}} {
		if window.info == nil {
			continue
		}
		reset := "-"
		if window.info.ResetAt != nil {
			reset = usageTime(*window.info.ResetAt)
		}
		if _, err := fmt.Fprintf(out, "  External %s\t%s\tResets %s\tRecorded %s\n",
			window.name, remainingLabel(window.info.RemainingPercent), reset, usageTime(window.info.RecordedAt)); err != nil {
			return err
		}
	}
	return nil
}
