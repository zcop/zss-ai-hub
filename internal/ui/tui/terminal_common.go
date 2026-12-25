package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
)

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
		ready, err := terminalWait(in, 75*time.Millisecond)
		if err != nil {
			return err
		}
		n := 0
		if ready {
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
				accept, receive := d.acceptsProxyPaste(), d.proxyPaste
				if d.login != nil && d.login.step == addImportPath {
					accept, receive = true, d.login.importPathPaste
				}
				if paste.consume(data[:n], span, !suspended && accept, receive) {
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
