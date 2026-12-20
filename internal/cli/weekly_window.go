package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"zss.local/zai/internal/manager"
)

func startWeeklyWindows(ctx context.Context, m *manager.Manager, out io.Writer, asJSON bool) error {
	report, err := m.StartWeeklyWindows(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(report)
	}
	if len(report.Results) == 0 {
		_, err = fmt.Fprintln(out, "No idle Codex profile needs a weekly window start.")
		return err
	}
	for _, item := range report.Results {
		if item.Reason == "" {
			if _, err = fmt.Fprintf(out, "%s\t%s\n", item.Account.Name, item.Outcome); err != nil {
				return err
			}
			continue
		}
		if _, err = fmt.Fprintf(out, "%s\t%s (%s)\n", item.Account.Name, item.Outcome, item.Reason); err != nil {
			return err
		}
	}
	return nil
}
