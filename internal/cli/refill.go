package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"zss.local/zai/internal/manager"
)

func refillCommand(ctx context.Context, m *manager.Manager, args []string, out io.Writer, jsonOutput bool) error {
	usage := errors.New("usage: zai usage codex <profile|@id> --refill [--credit-id ID --confirm] [--json]")
	if len(args) < 2 || args[0] == "" || args[1] != "--refill" {
		return usage
	}
	var creditID string
	if len(args) != 2 {
		if len(args) != 5 || args[2] != "--credit-id" || args[3] == "" || args[4] != "--confirm" {
			return usage
		}
		creditID = args[3]
	}
	var result manager.RefillResult
	var err error
	profileID, byID := strings.CutPrefix(args[0], "@")
	switch {
	case !byID:
		result, err = m.Refill(ctx, args[0], creditID, len(args) == 5)
	case creditID == "":
		result, err = m.ListRefillCreditsByID(ctx, profileID)
	default:
		result, err = m.RefillByID(ctx, profileID, creditID, true)
	}
	if err != nil {
		return err
	}
	return writeRefill(m, out, result, jsonOutput)
}

func (c codexCommands) activeRefillCommand(ctx context.Context, out io.Writer, asJSON bool) error {
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	result, err := m.ListActiveRefillCredits(ctx)
	if err != nil {
		return err
	}
	return writeRefill(m, out, result, asJSON)
}

func writeRefill(m *manager.Manager, out io.Writer, result manager.RefillResult, jsonOutput bool) error {
	if jsonOutput {
		return json.NewEncoder(out).Encode(result)
	}
	if result.Outcome != "" {
		_, err := fmt.Fprintf(out, "%s\t%s\t%s\tQuota refreshed %t\n", result.Name, result.CreditID, result.Outcome, result.QuotaRefreshed)
		return err
	}
	count := "unknown"
	if result.AvailableCount != nil {
		count = fmt.Sprint(*result.AvailableCount)
	}
	if _, err := fmt.Fprintf(out, "%s\tReset credits available %s\n", result.Name, count); err != nil {
		return err
	}
	for _, credit := range result.Credits {
		expiry := "-"
		if credit.ExpiresAt != nil {
			expiry = usageTime(*credit.ExpiresAt)
		}
		if _, err := fmt.Fprintf(out, "%s\t%s\t%s\tExpires %s\n", credit.ID, credit.Status, credit.ResetType, expiry); err != nil {
			return err
		}
	}
	available := m.AvailableRefillCredits(result)
	if len(available) == 0 && result.AvailableCount != nil && *result.AvailableCount > 0 {
		_, err := fmt.Fprintln(out, "No usable credit IDs were reported. Check again later.")
		return err
	}
	for _, credit := range available {
		if _, err := fmt.Fprintf(out, "To spend this credit, run\nzai usage codex @%s --refill --credit-id %s --confirm\n", result.ProfileID, credit.ID); err != nil {
			return err
		}
	}
	return nil
}
