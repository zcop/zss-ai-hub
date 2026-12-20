package manager

import (
	"context"
	"database/sql"
	"errors"
)

type PolicyPreset struct {
	Preset          string       `json:"preset"`
	Previous        SwitchPolicy `json:"previous"`
	Policy          SwitchPolicy `json:"policy"`
	EnabledProfiles int          `json:"enabled_profiles"`
	BlockedReason   string       `json:"blocked_reason,omitempty"`
	Warnings        []string     `json:"warnings,omitempty"`
	Applied         bool         `json:"applied"`
}

type PresetOptions struct {
	Threshold    *float64
	DaemonPolicy string
}

func ValidatePreset(name string) error {
	switch name {
	case "manual", "balanced", "aggressive", "custom":
		return nil
	default:
		return errors.New("choose the manual, balanced, aggressive or custom preset")
	}
}

func (m *Manager) ConfigurePreset(ctx context.Context, name string, apply bool) (PolicyPreset, error) {
	return m.ConfigurePresetWithOptions(ctx, name, apply, PresetOptions{})
}

// ConfigurePresetWithOptions enables quota rules and preserves family routing.
func (m *Manager) ConfigurePresetWithOptions(ctx context.Context, name string, apply bool, options PresetOptions) (PolicyPreset, error) {
	report := PolicyPreset{Preset: name, Previous: DefaultSwitchPolicy()}
	if err := ValidatePreset(name); err != nil {
		return report, err
	}
	if name != "custom" && (options.Threshold != nil || options.DaemonPolicy != "") {
		return report, errors.New("choose the custom preset to supply threshold or daemon policy")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	var tx *sql.Tx
	if m.db != nil {
		var err error
		tx, err = m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply})
		if err != nil {
			return report, err
		}
		defer tx.Rollback()
		report.Previous, err = m.readPolicy(tx)
		if err != nil {
			return report, err
		}
		// A read-only preview can predate the v2 removal column.
		query := "SELECT count(*) FROM profiles WHERE provider=? AND enabled=1"
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return report, err
		}
		if version >= 2 {
			query += " AND removed_at IS NULL"
		}
		if err := tx.QueryRowContext(ctx, query, m.provider.ID()).Scan(&report.EnabledProfiles); err != nil {
			return report, err
		}
	} else if apply {
		return report, errors.New("a writable catalog is required")
	}
	report.Policy = report.Previous
	report.Policy.QuotaPaused = false
	if name == "custom" {
		threshold := report.Policy.Threshold
		if report.Policy.Pools != "" {
			threshold = report.Policy.PoolThreshold
		}
		if options.Threshold != nil {
			threshold = *options.Threshold
		}
		report.Policy.Threshold, report.Policy.PoolThreshold = threshold, threshold
		if options.DaemonPolicy != "" {
			report.Policy.DaemonPolicy = options.DaemonPolicy
		}
	} else {
		report.Policy.Mode = "manual"
		report.Policy.Threshold, report.Policy.PoolThreshold = 10, 10
		report.Policy.DaemonPolicy = DaemonGraceful
		if name != "manual" {
			report.Policy.Mode = "auto"
		}
		if name == "aggressive" {
			report.Policy.DaemonPolicy = DaemonRestart
		}
	}
	if err := report.Policy.validate(); err != nil {
		return report, err
	}
	if report.Policy.Mode == "auto" && report.EnabledProfiles < 2 {
		report.BlockedReason = "need_two_enabled_profiles"
	}
	if report.Policy.DaemonPolicy == DaemonRestart {
		report.Warnings = append(report.Warnings, "Switching the standalone login can interrupt active turns and disconnect attached client windows.")
	}
	if !apply || report.BlockedReason != "" {
		return report, nil
	}
	if err := m.savePolicy(tx, report.Previous, report.Policy); err != nil {
		return report, err
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	report.Applied = true
	return report, nil
}
