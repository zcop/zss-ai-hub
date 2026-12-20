//go:build !linux && !darwin

package legacy

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
)

func ImportManager(context.Context, *manager.Manager, string, bool, bool) (Report, error) {
	return Report{}, errors.New("manager migration requires Linux or macOS")
}
