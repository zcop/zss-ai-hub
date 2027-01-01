//go:build windows

package desktop

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"golang.org/x/sys/windows"
)

func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func runDesktop(ctx context.Context, cli string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ui := newNativeUI(ctx, cli)
	ui.syncOnStart = true
	w := new(app.Window)
	w.Option(app.Title("Z AI Hub"), app.Size(1180, 760), app.MinSize(720, 460))
	ui.invalidate = w.Invalidate
	ui.accounts.pick = pickImportPath
	ui.accounts.pickTool = pickProviderPath
	ui.signIn = func(ctx context.Context, args []string) ([]byte, error) { return signInCommand(ctx, cli, args) }
	go func() {
		ui.initialize()
		var ops op.Ops
		for {
			switch e := w.Event().(type) {
			case app.Win32ViewEvent:
				ui.accounts.owner = e.HWND
			case app.FrameEvent:
				ui.frame(app.NewContext(&ops, e))
				e.Frame(&ops)
			case app.DestroyEvent:
				cancel()
				// Allow CommandContext to stop and reap an in-flight CLI process.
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
				// app.Main blocks even after the last Windows window closes.
				os.Exit(0)
			}
		}
	}()
	app.Main()
	return nil
}
