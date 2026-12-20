package tui

import (
	"context"
	"strings"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) showModels(p manager.Profile) operation {
	d.panel = panel{kind: panelModels, id: p.ID, text: "Reading available models..."}
	d.busy, d.modelsRequest = true, p.ID
	return d.profileAction(p.Provider, func(ctx context.Context, m *manager.Manager) string {
		models, err := m.Models(ctx, "@"+p.ID)
		if err != nil {
			return "Cannot load models. Check this profile and the native CLI."
		}
		lines := make([]string, 0, len(models))
		for _, model := range models {
			lines = append(lines, clean(model.ID)+"  "+clean(model.Name))
		}
		if len(lines) == 0 {
			return "No visible models."
		}
		return strings.Join(lines, "\n")
	})
}
