//go:build darwin || linux

package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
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

type catalog struct {
	agyPreview               manager.SwitchPreview
	agyNext                  string
	snapshot                 manager.DashboardSnapshot
	monitor                  monitor.State
	relay                    relay.State
	features                 *manager.Features
	home, proxyLink, storage string
	err                      error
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

// The terminal loop owns the model. A slow local catalog read and an explicit
// live check each have their own worker so navigation and exit stay responsive.
func (d *dashboard) loop(ctx context.Context, m *manager.Manager, in, out *os.File, workers *sync.WaitGroup) error {
	keys := keyboard{acceptMouse: true, reportPaste: true}
	var paste pasteBuffer
	var data [128]byte
	defer func() {
		clear(data[:])
		paste.reset()
		if v := d.panel.proxies; v != nil {
			v.clearForm()
		}
	}()
	catalogs := make(chan catalog, 1)
	completed := make(chan string, 1)
	run := func(op operation) {
		d.started = time.Now()
		workers.Go(func() { completed <- op(ctx, m) })
	}
	var previous string
	var lastCols, lastRows int
	var nextRead time.Time
	var elapsed time.Duration
	dirty := true
	reading, loaded := false, false
	fds := []unix.PollFd{{Fd: int32(in.Fd()), Events: unix.POLLIN}}
	for ctx.Err() == nil {
		clear(data[:])
		now := time.Now()
		select {
		case c := <-catalogs:
			reading = false
			if c.err != nil {
				return errors.New("cannot read the account catalog")
			}
			// A completed operation may have invalidated this in-flight
			// read. In that case a new one is scheduled immediately below.
			if !nextRead.IsZero() {
				d.agyPreview, d.agyNext = c.agyPreview, c.agyNext
				d.load(c.snapshot)
				d.setMonitor(c.monitor)
				d.relay = c.relay
				d.features, d.workingHome = c.features, c.home
				d.proxyLink, d.storage = c.proxyLink, c.storage
				if op := d.onOpen(); op != nil {
					run(op)
				}
				loaded, dirty = true, true
			}
		case result := <-completed:
			if d.complete(result) {
				return nil
			}
			dirty = true
			nextRead = time.Time{}
		default:
		}
		if !reading && !now.Before(nextRead) {
			reading = true
			nextRead = now.Add(redrawIntervals[d.redraw])
			workers.Go(func() {
				snapshot, err := m.DashboardSnapshot(ctx)
				c := catalog{snapshot: snapshot, err: err, monitor: monitor.State{Status: "unknown"}}
				if err == nil && d.agy != nil {
					agy, e := d.agy.DashboardSnapshot(ctx)
					c.err = e
					c.agyPreview, c.agyNext = agy.Preview, agy.CandidateID
					c.snapshot.Profiles = append(c.snapshot.Profiles, agy.Profiles...)
					for id := range agy.EligibleIDs {
						c.snapshot.EligibleIDs[id] = true
					}
				}
				if features, err := m.Features(ctx); err == nil {
					c.features = &features
				}
				c.home, _ = m.DefaultHome()
				c.proxyLink = legacyProxyLink(c.home)
				c.storage = "unknown"
				if c.home != "" {
					if mode, err := (codex.Adapter{}).ConfiguredCredentialMode(c.home); err == nil {
						c.storage = mode
					}
				}
				if state, err := relay.Status(m.Root()); err == nil {
					c.relay = state
				} else {
					c.relay.Status = "unknown"
				}
				if state, err := monitor.Status(m.Root()); err == nil {
					c.monitor = state
				}
				catalogs <- c
			})
		}
		cols, rows, err := terminalSize(out)
		if err != nil {
			return err
		}
		if cols != lastCols || rows != lastRows {
			previous, dirty = "", true
			lastCols, lastRows = cols, rows
			if cols < minCols || rows < minRows {
				paste.reset()
			}
		}
		if d.busy && now.Sub(d.started)/time.Second != elapsed {
			elapsed, dirty = now.Sub(d.started)/time.Second, true
		}
		if dirty {
			frame := "Loading profiles..."
			if loaded || cols < minCols || rows < minRows {
				frame = d.view(cols, rows, now)
			}
			if frame != previous {
				if _, err := io.WriteString(out, screenUpdate(previous, frame)); err != nil {
					return err
				}
				previous = frame
			}
			dirty = false
		}
		n, err := unix.Poll(fds, 75)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n > 0 {
			if fds[0].Revents&unix.POLLIN == 0 {
				return io.EOF
			}
			n, err = in.Read(data[:])
			if err != nil {
				return err
			}
		}
		pressed := keys.read(data[:n], time.Now())
		if len(pressed) == 0 {
			continue
		}
		// The window may have shrunk during Poll. Ignore actions until
		// there is enough room for the user to see their target again.
		currentCols, currentRows, err := terminalSize(out)
		if err != nil {
			return err
		}
		suspended := !loaded || min(cols, currentCols) < minCols || min(rows, currentRows) < minRows
		if r := d.panel.refill; r != nil && (cols != currentCols || rows != currentRows) {
			// The window could return to its old size before the next frame.
			// Invalidate the dialog here as well as on normal resize redraws.
			r.use, r.layout = false, refillLayout{}
			suspended, dirty = true, true
		}
		pasteIndex := 0
		for _, key := range pressed {
			if key == keyPaste {
				span := keys.pastes[pasteIndex]
				pasteIndex++
				if paste.consume(data[:n], span, !suspended && d.acceptsProxyPaste(), d.proxyPaste) {
					dirty = true
				}
				continue
			}
			var mouse mouseEvent
			if key == keyMouse {
				mouse, keys.events = keys.events[0], keys.events[1:]
				if suspended || cols != currentCols || rows != currentRows {
					continue
				}
			}
			if suspended && (key == 'q' || key == 'Q' || key == 3) || !suspended && d.quit(key) {
				d.login = nil
				return nil
			}
			if suspended {
				continue
			}
			d.startupNotice = ""
			dirty = true
			before := d.redraw
			var op operation
			if key == keyMouse {
				op = d.mouseAction(mouse)
			} else {
				op = d.action(key)
			}
			if d.redraw != before || d.reloadRequested {
				d.reloadRequested = false
				nextRead = time.Time{}
			}
			if op != nil {
				run(op)
			}
			if d.login != nil && d.login.method != 0 {
				return nil
			}
		}
	}
	return ctx.Err()
}

// Only repaint changed lines. A ticking refresh timer should not resend
// the table over SSH. Resize starts a complete redraw in the alternate screen.
func screenUpdate(previous, frame string) string {
	if previous == "" {
		return "\x1b[H" + strings.ReplaceAll(frame, "\r\n", "\x1b[K\r\n") + "\x1b[J"
	}
	old, lines := strings.Split(previous, "\r\n"), strings.Split(frame, "\r\n")
	var out strings.Builder
	for i, line := range lines {
		if i < len(old) && line == old[i] {
			continue
		}
		fmt.Fprintf(&out, "\x1b[%d;1H%s\x1b[K", i+1, line)
	}
	if len(lines) < len(old) {
		fmt.Fprintf(&out, "\x1b[%d;1H\x1b[J", len(lines)+1)
	}
	return out.String()
}
