package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
)

func featureCommand(ctx context.Context, action string, args []string, out io.Writer, asJSON bool) error {
	var m *manager.Manager
	var err error
	if action == "status" {
		if len(args) != 0 {
			return errors.New("usage: zai status features [--json]")
		}
		root, err := managerRoot()
		if err != nil {
			return err
		}
		m, err = manager.PreviewCatalog(root, codex.Adapter{})
		if err != nil {
			return err
		}
	} else {
		m, err = codexManager()
		if err != nil {
			return err
		}
	}
	defer m.Close()
	if action != "status" {
		if err := m.SetFeatures(ctx, args, action == "enable"); err != nil {
			return err
		}
	}
	features, err := m.Features(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(features)
	}
	_, err = fmt.Fprintf(out, "Dashboard %t\nAuto-refresh %t\nLog watch %t\nProxy and relay %t\nWeekly window start %t\nAuto-start %t\n",
		features.Dashboard, features.AutoRefresh, features.LogWatch, features.Proxy, features.WeeklyStart, features.AutoStart)
	return err
}
