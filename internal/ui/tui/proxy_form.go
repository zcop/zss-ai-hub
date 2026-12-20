package tui

import (
	"bytes"
	"slices"
	"strconv"
	"unicode/utf8"

	"zss.local/zai/internal/manager"
)

type proxyField byte

const (
	proxyInput proxyField = iota
	proxyName
	proxyScheme
	proxyPool
	proxySeats
	proxyConcurrent
	proxyEnabled
)

var proxySchemes = []string{"http", "https", "socks5", "socks5h"}
var proxyPools = []string{"manual", "auto-fill", "dynamic"}

type proxyForm struct {
	source   byte
	options  manager.ProxyImportOptions
	data     []byte
	focus    int
	overflow bool
	pasted   bool
	number   bool
}

func newProxyForm(source byte) *proxyForm {
	return &proxyForm{source: source, options: manager.ProxyImportOptions{
		Single: source == 'A', Scheme: "http", Pool: "manual", Seats: 1,
	}}
}

func (f *proxyForm) fields() []proxyField {
	fields := []proxyField{proxyInput}
	if f.options.Single {
		fields = append(fields, proxyName)
	}
	fields = append(fields, proxyScheme, proxyPool)
	if f.options.Pool != "dynamic" {
		fields = append(fields, proxySeats)
	}
	return append(fields, proxyConcurrent)
}

func (d *dashboard) acceptsProxyPaste() bool {
	v := d.panel.proxies
	return !d.busy && v != nil && v.form != nil && v.preview == nil && v.form.focus == 0
}

func (f *proxyForm) appendInput(data ...byte) {
	old := f.data
	f.data = append(old, data...)
	if len(f.data) > cap(old) {
		clear(old)
	}
}

// Only explicit entry fields accept a terminal paste. No access to a local
// or remote machine's system clipboard is required.
func (d *dashboard) proxyPaste(data []byte, overflow bool) {
	if !d.acceptsProxyPaste() {
		return
	}
	v := d.panel.proxies
	f := v.form
	v.message = ""
	if f.source == 'I' {
		data = bytes.TrimSpace(data)
		if bytes.ContainsAny(data, "\r\n\x00\x1b:") {
			v.message = "Paste a file path here. Use V for a list."
			return
		}
	}
	separate := f.source == 'V' && len(f.data) > 0 && f.data[len(f.data)-1] != '\n' && f.data[len(f.data)-1] != '\r'
	size := len(data) + len(f.data)
	if separate {
		size++
	}
	if overflow || size > manager.MaxProxyImportBytes {
		clear(f.data)
		f.data, f.overflow = nil, true
		v.message = "Paste too large. Ctrl+U clears the input."
		return
	}
	if separate {
		f.appendInput('\n')
	}
	f.appendInput(data...)
	f.pasted, f.overflow = true, false
}

func (d *dashboard) proxyFormKey(key byte) operation {
	v := d.panel.proxies
	f := v.form
	fields := f.fields()
	field := fields[f.focus]
	switch key {
	case keyDown, '\t', keyUp, keyBackTab:
		step := 1
		if key == keyUp || key == keyBackTab {
			step = -1
		}
		f.focus = (f.focus + step + len(fields)) % len(fields)
		f.number = false
		return nil
	case '\r', '\n':
		if field == proxyInput && f.source == 'V' && !f.pasted {
			// Unbracketed multiline input stays inside the private field.
			key = '\n'
			break
		}
		return d.reviewProxies()
	case keyRefill: // Ctrl+R
		return d.reviewProxies()
	}
	v.message = ""
	switch field {
	case proxyInput:
		switch {
		case key == 21:
			clear(f.data)
			f.data, f.overflow, f.pasted = nil, false, false
		case key == 8 || key == 127:
			_, n := utf8.DecodeLastRune(f.data)
			clear(f.data[len(f.data)-n:])
			f.data = f.data[:len(f.data)-n]
		case key >= ' ' && key < 127 || key == '\n':
			if len(f.data) >= manager.MaxProxyImportBytes {
				f.overflow = true
				v.message = "Input too large. Ctrl+U clears the input."
			} else {
				f.appendInput(key)
			}
		}
	case proxyName:
		name := f.options.Name
		switch {
		case key == 21:
			f.options.Name = ""
		case key == 8 || key == 127:
			f.options.Name = name[:max(0, len(name)-1)]
		case nameCharacter(key, len(name)):
			f.options.Name += string(key)
		default:
			v.message = "Use lowercase letters, digits, - and _."
		}
	case proxyScheme, proxyPool:
		value, choices := &f.options.Scheme, proxySchemes
		if field == proxyPool {
			value, choices = &f.options.Pool, proxyPools
		}
		*value = proxyChoice(key, *value, choices)
	case proxySeats, proxyConcurrent:
		v.message = proxyNumber(key, field, &f.options.Seats, &f.options.MaxConcurrent, &f.number)
	}
	return nil
}

func proxyChoice(key byte, value string, choices []string) string {
	i := slices.Index(choices, value)
	switch key {
	case keyLeft:
		return choices[(i+len(choices)-1)%len(choices)]
	case keyRight, ' ':
		return choices[(i+1)%len(choices)]
	}
	return value
}

func proxyNumber(key byte, field proxyField, seats, concurrent *int, number *bool) string {
	value, minimum, limit := seats, 1, 9999
	if field == proxyConcurrent {
		value, minimum, limit = concurrent, 0, 1024
	}
	switch {
	case key == keyLeft || key == keyRight:
		delta := 1
		if key == keyLeft {
			delta = -1
		}
		*value, *number = max(minimum, min(limit, *value+delta)), false
	case key == 8 || key == 127:
		*value = max(minimum, *value/10)
		*number = *value > minimum
	case key >= '0' && key <= '9':
		n := int(key - '0')
		if *number {
			n += 10 * *value
		}
		if n < minimum || n > limit {
			if field == proxyConcurrent {
				return "Enter 0 for Unlimited or 1 to " + strconv.Itoa(limit) + "."
			}
			return "Enter 1 to " + strconv.Itoa(limit) + "."
		}
		*value, *number = n, true
	}
	return ""
}
