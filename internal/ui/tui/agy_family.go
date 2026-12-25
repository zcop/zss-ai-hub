package tui

import (
	"strings"

	"zss.local/zai/internal/manager"
)

func agyFamilyLabel(family string) string {
	switch family {
	case "gemini":
		return "Gemini"
	case "other":
		return "Claude/GPT"
	}
	return quotaIdentifier(family)
}

// With no active profile, the preview can lack a family. The selected
// profile still carries the manager's family for ranking and display.
func (d *dashboard) agyFamily() string {
	if d.agyPreview.Family != "" {
		return d.agyPreview.Family
	}
	if p, ok := d.selected(); ok && p.Provider == agyID && p.QuotaFamily != "" {
		return p.PrimaryFamily()
	}
	return "gemini"
}

func agyPoolLabels(p manager.SwitchPolicy) string {
	names := strings.Split(p.Pools, ",")
	for i, name := range names {
		names[i] = agyFamilyLabel(name)
	}
	return strings.ToUpper(p.Match) + " " + strings.Join(names, ", ")
}
