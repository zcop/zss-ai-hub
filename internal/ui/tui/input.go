package tui

import (
	"time"

	"zss.local/zai/internal/manager"
)

const keyRefill byte = 18 // Ctrl+R

// Key events occupy the range above the dashboard's ASCII input.
const (
	keyUp byte = 0x80 + iota
	keyDown
	keyLeft
	keyRight
	keyHome
	keyEnd
	keyPageUp
	keyPageDown
	keyF1
	keyF2
	keyF3
	keyF4
	keyF5
	keyF6
	keyBackTab
	keyMouse
	keyPaste
)

var terminalKeys = map[string]byte{
	"\x1b[A": keyUp, "\x1bOA": keyUp,
	"\x1b[B": keyDown, "\x1bOB": keyDown,
	"\x1b[C": keyRight, "\x1bOC": keyRight,
	"\x1b[D": keyLeft, "\x1bOD": keyLeft,
	"\x1b[H": keyHome, "\x1bOH": keyHome, "\x1b[1~": keyHome, "\x1b[7~": keyHome,
	"\x1b[F": keyEnd, "\x1bOF": keyEnd, "\x1b[4~": keyEnd, "\x1b[8~": keyEnd,
	"\x1b[5~": keyPageUp, "\x1b[6~": keyPageDown, "\x1b[Z": keyBackTab,
	"\x1bOP": keyF1, "\x1b[11~": keyF1, "\x1b[[A": keyF1,
	"\x1bOQ": keyF2, "\x1b[12~": keyF2, "\x1b[[B": keyF2,
	"\x1bOR": keyF3, "\x1b[13~": keyF3, "\x1b[[C": keyF3,
	"\x1bOS": keyF4, "\x1b[14~": keyF4, "\x1b[[D": keyF4,
	"\x1b[15~": keyF5, "\x1b[[E": keyF5, "\x1b[17~": keyF6,
}

// SSH can split a key or terminal report across reads. Only a lone Escape
// times out. After a prefix, consume the entire sequence before taking input.
type keyboard struct {
	sequence    string
	started     time.Time
	mouse       int
	control     bool
	escape      bool
	paste       bool
	matched     int
	reportPaste bool
	pastes      []pasteSpan
	acceptMouse bool
	report      mouseReport
	events      []mouseEvent
}

func (k *keyboard) read(data []byte, now time.Time) []byte {
	k.events = k.events[:0]
	k.pastes = k.pastes[:0]
	var keys []byte
	// Keep only offsets into this read. Earlier keys in the same read
	// may open or close the only dialog allowed to receive a paste.
	var start int
	var first bool
	pasteThrough := func(end int, last bool) {
		if k.reportPaste {
			k.pastes = append(k.pastes, pasteSpan{start, end, first, last})
			keys = append(keys, keyPaste)
		}
	}
	if k.sequence == "\x1b" && now.Sub(k.started) >= 150*time.Millisecond {
		k.sequence = ""
		keys = append(keys, 27)
	}
	for i, ch := range data {
		switch {
		case k.paste:
			// Pasted bytes are never interpreted as commands or mouse reports.
			if ch == pasteEnd[k.matched] {
				k.matched++
				if k.matched == len(pasteEnd) {
					pasteThrough(i+1, true)
					k.paste, k.matched = false, 0
				}
			} else if ch == 27 {
				k.matched = 1
			} else {
				k.matched = 0
			}
		case ch == 3:
			return []byte{3}
		case k.mouse > 0:
			k.mouse--
		case k.control:
			// OSC, DCS and similar replies end with BEL or ESC followed by '\'.
			if ch == 7 || k.escape && ch == '\\' {
				k.control = false
			}
			k.escape = ch == 27
		case ch == 27:
			k.sequence = "\x1b"
			k.started = now
		case k.sequence != "":
			if key := k.decode(ch); key != 0 {
				keys = append(keys, key)
			}
			if k.paste {
				start, first = i+1, true
			}
		case ch >= ' ' && ch <= 127 || ch >= 2 && ch <= 8 || ch == 12 || ch == 15 || ch == 16 || ch == keyRefill || ch == 20 || ch == 21 || ch == 23 || ch == 24 || ch == '\t' || ch == '\r' || ch == '\n':
			keys = append(keys, ch)
		}
	}
	if k.paste && len(data) != 0 {
		pasteThrough(len(data), false)
	}
	return keys
}

const (
	proxyPasteLimit = manager.MaxProxyImportBytes
	pasteEnd        = "\x1b[201~"
)

type pasteSpan struct {
	start, end  int
	first, last bool
}

type pasteBuffer struct {
	data             []byte
	active, overflow bool
}

func (p *pasteBuffer) reset() {
	clear(p.data)
	*p = pasteBuffer{}
}

// A paste must begin and end in a visible, accepting dialog. The final
// marker can straddle reads, so hold it until the keyboard recognizes it.
// The receiver may borrow the payload only for the duration of the call.
func (p *pasteBuffer) consume(data []byte, span pasteSpan, accept bool, receive func([]byte, bool)) bool {
	if !accept {
		p.reset()
		return false
	}
	if span.first {
		p.reset()
		p.active = true
	}
	if !p.active {
		return false
	}
	part := data[span.start:span.end]
	if len(p.data)+len(part) > proxyPasteLimit+len(pasteEnd) {
		clear(p.data)
		p.data, p.overflow = nil, true
	} else if !p.overflow {
		old := p.data
		p.data = append(p.data, part...)
		if len(p.data) > cap(old) {
			clear(old)
		}
	}
	if !span.last {
		return false
	}
	defer p.reset()
	if p.overflow {
		receive(nil, true)
	} else {
		receive(p.data[:len(p.data)-len(pasteEnd)], false)
	}
	return true
}

func (k *keyboard) decode(ch byte) byte {
	if k.acceptMouse && k.sequence == "\x1b[<" {
		if ch >= 0x40 && ch <= 0x7e {
			k.sequence = ""
			if event, ok := k.report.finish(ch); ok {
				k.events = append(k.events, event)
				return keyMouse
			}
		} else {
			k.report.add(ch)
		}
		return 0
	}
	// Cap storage even for long, unsupported CSI reports. Keep consuming
	// parameters until a final byte so none become dashboard shortcuts.
	if len(k.sequence) < 8 {
		k.sequence += string(ch)
	}
	switch k.sequence {
	case "\x1b[<":
		k.report = mouseReport{}
		return 0
	case "\x1b[", "\x1bO", "\x1b[[":
		return 0
	case "\x1b]", "\x1bP", "\x1bX", "\x1b^", "\x1b_":
		k.control = true
	case "\x1b[M":
		k.mouse = 3 // X10 reports include a button and two coordinates.
	case "\x1b[200~":
		k.paste = true
	default:
		if ch < 0x40 || ch > 0x7e {
			return 0
		}
	}
	key := terminalKeys[k.sequence]
	k.sequence = ""
	return key
}
