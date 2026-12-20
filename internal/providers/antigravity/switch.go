package antigravity

import (
	"errors"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity/worker"
)

func (a Adapter) WorkerIdle(root string) (bool, error) {
	err := a.WithWorkerSwitch(root, func() error { return nil })
	if errors.Is(err, worker.ErrSwitchBusy) {
		return false, nil
	}
	return err == nil, err
}

func (Adapter) WithWorkerSwitch(root string, selectProfile func() error) error {
	err := worker.WithSwitchLock(root, true, selectProfile)
	if errors.Is(err, worker.ErrSwitchBusy) {
		return errors.Join(provider.ErrWorkerBusy, err)
	}
	return err
}
