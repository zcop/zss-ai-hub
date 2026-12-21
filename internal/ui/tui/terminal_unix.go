//go:build darwin || linux

package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
)

var ErrTTY = errors.New("the dashboard requires an interactive input and output terminal")

// Interactive checks both streams without entering raw mode or writing output.
func Interactive(terminal manager.Terminal) bool {
	_, _, original := terminalFiles(terminal)
	return original != nil
}

func terminalFiles(terminal manager.Terminal) (*os.File, *os.File, *unix.Termios) {
	in, ok := terminal.In.(*os.File)
	out, writable := terminal.Out.(*os.File)
	if !ok || !writable || in == nil || out == nil {
		return nil, nil, nil
	}
	original, err := unix.IoctlGetTermios(int(in.Fd()), getTerminal)
	if err != nil {
		return nil, nil, nil
	}
	if _, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ); err != nil {
		return nil, nil, nil
	}
	return in, out, original
}

func terminalSize(out *os.File) (int, int, error) {
	size, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0, err
	}
	if size.Col == 0 && size.Row == 0 {
		return 80, 24, nil
	}
	return int(size.Col), int(size.Row), nil
}

func terminalWait(in *os.File, timeout time.Duration) (bool, error) {
	fds := []unix.PollFd{{Fd: int32(in.Fd()), Events: unix.POLLIN}}
	ms := int(timeout / time.Millisecond)
	if ms < 0 {
		ms = 0
	}
	n, err := unix.Poll(fds, ms)
	if err == unix.EINTR {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	if fds[0].Revents&unix.POLLIN == 0 {
		return false, io.EOF
	}
	return true, nil
}

// RunWithNotice shows the setup result until the first dashboard input.
func RunWithNotice(ctx context.Context, m *manager.Manager, terminal manager.Terminal, notice string) error {
	in, out, original := terminalFiles(terminal)
	if original == nil {
		return ErrTTY
	}
	fd := int(in.Fd())
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, unix.SIGHUP, unix.SIGTERM)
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
		// Restore canonical input, leave the alternate screen, and stop all
		// readers before giving the provider exclusive access to the terminal.
		// Route private prompts only to the verified TTY, never redirected
		// stderr. No provider output is captured into dashboard state.
		d.message = d.runLogin(ctx, m, manager.Terminal{In: in, Out: out, Err: out})
		// A canceled provider subprocess may have exited before restoring
		// its own settings. Flush any unread sign-in bytes before resuming.
		if err := unix.IoctlSetTermios(fd, setTerminal, original); err != nil {
			return err
		}
		d.login = nil
	}
	return ctx.Err()
}

func (d *dashboard) interact(ctx context.Context, m *manager.Manager, in, out *os.File, original *unix.Termios) (err error) {
	var workers sync.WaitGroup
	defer workers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	fd := int(in.Fd())
	settings := *original
	settings.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	settings.Iflag &^= unix.IXON | unix.ICRNL
	settings.Cc[unix.VMIN], settings.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, setTerminal, &settings); err != nil {
		return err
	}
	defer func() {
		_, screenErr := io.WriteString(out, "\x1b[?1006l\x1b[?1000l\x1b[?2004l\x1b[?25h\x1b[?1049l")
		err = errors.Join(err, screenErr, unix.IoctlSetTermios(fd, setTerminal, original))
	}()
	if _, err := io.WriteString(out, "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[?1000h\x1b[?1006h"); err != nil {
		return err
	}
	return d.loop(ctx, m, in, out, &workers)
}
