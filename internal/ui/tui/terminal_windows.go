//go:build windows

package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
)

// windowsConsoleState holds the modes changed for the dashboard lifetime.
// Keeping both modes lets a login subprocess use the same console after the
// alternate screen is restored, and makes every exit path restore the caller.
type windowsConsoleState struct {
	in, out         windows.Handle
	inMode, outMode uint32
}

var (
	ErrTTY       = errors.New("the dashboard requires an interactive Windows console")
	errWindowsVT = errors.New("the dashboard requires a Windows console with virtual-terminal support")
)

// Interactive checks for real console handles. This works in both PowerShell
// and cmd.exe, and rejects redirected input or output before changing modes.
func Interactive(terminal manager.Terminal) bool {
	_, _, state := terminalFiles(terminal)
	return state != nil
}

func terminalFiles(terminal manager.Terminal) (*os.File, *os.File, *windowsConsoleState) {
	in, ok := terminal.In.(*os.File)
	out, writable := terminal.Out.(*os.File)
	if !ok || !writable || in == nil || out == nil {
		return nil, nil, nil
	}
	inHandle, outHandle := windows.Handle(in.Fd()), windows.Handle(out.Fd())
	var inMode, outMode uint32
	if err := windows.GetConsoleMode(inHandle, &inMode); err != nil {
		return nil, nil, nil
	}
	if err := windows.GetConsoleMode(outHandle, &outMode); err != nil {
		return nil, nil, nil
	}
	return in, out, &windowsConsoleState{
		in: inHandle, out: outHandle, inMode: inMode, outMode: outMode,
	}
}

func terminalSize(out *os.File) (int, int, error) {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(windows.Handle(out.Fd()), &info); err != nil {
		return 0, 0, err
	}
	cols := int(info.Window.Right-info.Window.Left) + 1
	rows := int(info.Window.Bottom-info.Window.Top) + 1
	if cols <= 0 || rows <= 0 {
		return 80, 24, nil
	}
	return cols, rows, nil
}

func terminalWait(in *os.File, timeout time.Duration) (bool, error) {
	ms := timeout / time.Millisecond
	if ms < 0 {
		ms = 0
	}
	event, err := windows.WaitForSingleObject(windows.Handle(in.Fd()), uint32(ms))
	if err != nil {
		return false, err
	}
	switch event {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	default:
		return false, io.EOF
	}
}

func restoreWindowsConsole(state *windowsConsoleState) error {
	if state == nil {
		return nil
	}
	var err error
	if e := windows.SetConsoleMode(state.in, state.inMode); e != nil {
		err = errors.Join(err, e)
	}
	if e := windows.SetConsoleMode(state.out, state.outMode); e != nil {
		err = errors.Join(err, e)
	}
	return err
}

// RunWithNotice shows the setup result until the first dashboard input.
func RunWithNotice(ctx context.Context, m *manager.Manager, terminal manager.Terminal, notice string) error {
	in, out, original := terminalFiles(terminal)
	if original == nil {
		return ErrTTY
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	agy, err := manager.New(m.Root(), antigravity.Adapter{})
	if err != nil {
		return errors.New("cannot open the Antigravity catalog")
	}
	defer agy.Close()
	d := dashboard{
		agy:           agy,
		startupNotice: notice,
		redraw:        1,
		color:         os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb",
		foreground:    &foregroundControl{lifetime: ctx, agy: agy},
		catalogRoot:   m.Root(),
	}
	defer func() { _ = d.foreground.current().Stop(context.Background()) }()
	for ctx.Err() == nil {
		if err := d.interact(ctx, m, in, out, original); err != nil {
			return err
		}
		if d.login == nil || d.login.method == 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Give the provider exclusive access to the canonical console while
		// preserving the verified console handles for its prompts.
		d.message = d.runLogin(ctx, m, manager.Terminal{In: in, Out: out, Err: out})
		if err := restoreWindowsConsole(original); err != nil {
			return err
		}
		d.login = nil
	}
	return ctx.Err()
}

func (d *dashboard) interact(ctx context.Context, m *manager.Manager, in, out *os.File, original *windowsConsoleState) (err error) {
	var workers sync.WaitGroup
	defer workers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	inputMode := original.inMode
	// Resize is read from GetConsoleScreenBufferInfo on every redraw. Leaving
	// window records enabled would enqueue a console event that can wake the
	// handle without producing a virtual-terminal byte, making the subsequent
	// ReadFile wait before the catalog result is processed. Mouse input remains
	// enabled for the VT mouse sequences requested below.
	inputMode &^= windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT | windows.ENABLE_WINDOW_INPUT | windows.ENABLE_QUICK_EDIT_MODE | windows.ENABLE_INSERT_MODE
	inputMode |= windows.ENABLE_EXTENDED_FLAGS | windows.ENABLE_VIRTUAL_TERMINAL_INPUT
	if e := windows.SetConsoleMode(original.in, inputMode); e != nil {
		return errors.Join(errWindowsVT, e)
	}
	// PowerShell and cmd can leave focus or resize records queued before the
	// dashboard takes ownership of the console. They are stale for this frame
	// and would make WaitForSingleObject report readable before a key exists.
	if e := windows.FlushConsoleInputBuffer(original.in); e != nil {
		_ = restoreWindowsConsole(original)
		return e
	}
	outputMode := original.outMode | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.DISABLE_NEWLINE_AUTO_RETURN
	if e := windows.SetConsoleMode(original.out, outputMode); e != nil {
		_ = restoreWindowsConsole(original)
		return errors.Join(errWindowsVT, e)
	}
	defer func() {
		_, screenErr := io.WriteString(out, "\x1b[?1006l\x1b[?1000l\x1b[?2004l\x1b[?25h\x1b[?1049l")
		err = errors.Join(err, screenErr, restoreWindowsConsole(original))
	}()
	if _, e := io.WriteString(out, "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[?1000h\x1b[?1006h"); e != nil {
		return e
	}
	// Alternate-screen and mouse mode changes can themselves leave a console
	// record queued. Discard those setup records before the first dashboard
	// poll so the catalog can render without waiting for a key.
	if e := windows.FlushConsoleInputBuffer(original.in); e != nil {
		return e
	}
	return d.loop(ctx, m, in, out, &workers)
}
