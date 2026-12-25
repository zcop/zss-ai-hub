package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"zss.local/zai/internal/manager"
)

const switchFailureUsage = `switch codex --failure-binding [--json]
      Identify the current activation before an external Codex request.
  switch codex --report-failure quota|auth --binding <token>
              [--family codex|review] [--for <duration>] [--json]
      Record a failure for that activation and apply the saved switch policy.`

func (c quotaCommands) failureBinding(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: zai switch %s --failure-binding [--json]", c.name())
	}
	m, err := c.preview()
	if err != nil {
		return err
	}
	defer m.Close()
	binding, err := m.BindFailure(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			Binding manager.FailureBinding `json:"binding"`
		}{binding})
	}
	_, err = fmt.Fprintln(out, binding.Token)
	return err
}

func (c quotaCommands) reportFailure(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	families := c.adapter.Families()
	usage := fmt.Errorf("usage: zai switch %s --report-failure quota|auth --binding <token> [--family %s|%s] [--for <duration>] [--json]", c.name(), families.Primary, families.Alternate)
	if len(args) < 3 || len(args)%2 == 0 || (args[0] != "quota" && args[0] != "auth") {
		return usage
	}
	report := manager.FailureReport{Kind: args[0], Hold: time.Hour}
	seen := make(map[string]bool, 3)
	for i := 1; i < len(args); i += 2 {
		key, value := args[i], args[i+1]
		if seen[key] || value == "" {
			return usage
		}
		seen[key] = true
		switch key {
		case "--binding":
			report.Token = value
		case "--family":
			if value != families.Primary && value != families.Alternate {
				return usage
			}
			report.Family = value
		case "--for":
			hold, err := time.ParseDuration(value)
			if err != nil || hold < 0 {
				return errors.New("use a non-negative duration such as 30m or 0s")
			}
			report.Hold = hold
		default:
			return usage
		}
	}
	if report.Token == "" {
		return usage
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	result, err := m.ReportFailure(ctx, report)
	if result.Reason == "" {
		return err
	}
	if asJSON {
		return errors.Join(err, json.NewEncoder(out).Encode(struct {
			Report manager.FailureOutcome `json:"report"`
		}{result}))
	}
	if result.Switched {
		_, writeErr := fmt.Fprintf(out, "Recorded %s failure and switched %s to %s.\n", result.Kind, result.Previous, result.Active)
		return errors.Join(err, writeErr)
	}
	reason := switchExplanation(result.Reason, c.name())
	if result.Reason == "invalid_auth_disabled" {
		reason = "Automatic switching on invalid authentication is disabled."
	}
	_, writeErr := fmt.Fprintf(out, "Active %s\t%s\n", displayName(result.Active), reason)
	return errors.Join(err, writeErr)
}
