//go:build darwin && cgo

package desktop

import (
	"context"
	"os"
	"os/exec"
	"time"

	"gioui.org/app"
	"gioui.org/op"
)

// macOS launches the CLI as a child process without a shell window. The
// desktop process itself owns the native Gio window and event loop.
func configureCommand(*exec.Cmd) {}

func runDesktop(ctx context.Context, cli string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ui := newNativeUI(ctx, cli)
	w := new(app.Window)
	w.Option(app.Title("Z AI Hub"), app.Size(1180, 760), app.MinSize(720, 460))
	ui.invalidate = w.Invalidate
	ui.accounts.pick = pickImportPath
	ui.signIn = func(ctx context.Context, args []string) ([]byte, error) {
		return signInCommand(ctx, cli, args)
	}
	go func() {
		ui.start(action{Action: "snapshot"})
		var ops op.Ops
		for {
			switch e := w.Event().(type) {
			case app.FrameEvent:
				ui.frame(app.NewContext(&ops, e))
				e.Frame(&ops)
			case app.DestroyEvent:
				cancel()
				if ui.busy != "" {
					select {
					case <-ui.result:
					case <-time.After(3 * time.Second):
					}
				}
				if e.Err != nil {
					ReportError(e.Err)
					os.Exit(1)
				}
				// Gio's Unix app.Main keeps the process alive after the last
				// window closes, so terminate after restoring command state.
				os.Exit(0)
			}
		}
	}()
	app.Main()
	return nil
}
