package antigravity

import (
	"context"
	"os"
	"path/filepath"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity/worker"
)

var _ provider.Worker = Adapter{}

func (a Adapter) StageWorkerHome(ctx context.Context, home, source string) error {
	saved, err := loadLogin(source, false)
	if err != nil {
		return err
	}
	if err = protectHome(home); err != nil {
		return err
	}
	dir := filepath.Join(home, ".gemini", cliDir)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, saved.name), saved.raw, 0600); err != nil {
		return err
	}
	if saved.marker {
		if err = os.WriteFile(filepath.Join(dir, sessionMarker), nil, 0600); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return worker.StageHistory(home, a.SharedHistory)
}

func (Adapter) CheckWorker(home string) error {
	_, err := worker.ResolveHistory(filepath.Join(home, ".gemini"))
	return err
}
