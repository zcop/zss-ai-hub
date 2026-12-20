package provider

import (
	"context"
	"errors"
)

var ErrWorkerBusy = errors.New("native worker is busy")

var ErrDaemonBusy = errors.New("the client has an active or waiting turn")

type DaemonState interface {
	DaemonState(ctx context.Context, home string) string
}

type ForcedSwitch interface {
	PauseForForcedSwitch(ctx context.Context, home string) (resume func() error, err error)
}

type DaemonController interface {
	ControlDaemon(ctx context.Context, home, action string) (string, error)
}

type ForcedDaemonController interface {
	ForceControlDaemon(ctx context.Context, home, action string) (string, error)
}

type DaemonThreadCounts struct {
	Loaded  int `json:"loaded"`
	Active  int `json:"active"`
	Waiting int `json:"waiting"`
}

type DaemonStatus struct {
	Status  string              `json:"status"`
	Threads *DaemonThreadCounts `json:"threads,omitempty"`
}

type DaemonThreads interface {
	DaemonThreads(ctx context.Context, home string) DaemonStatus
}

// LogPosition stores no message text. File identity and offsets let a
// restarted watcher ignore records it already handled.
type LogPosition struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
	Offset int64  `json:"offset"`
}

// Worker uses a private native home per account. The provider stages the
// complete login and serializes selection changes against native turns.
type Worker interface {
	StageWorkerHome(ctx context.Context, home, source string) error
	CheckWorker(home string) error
	WorkerIdle(root string) (bool, error)
	WithWorkerSwitch(root string, selectProfile func() error) error
}
