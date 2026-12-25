package failure

import (
	"bytes"
	"sync"
)

// Diagnostics drains stderr, retaining only a parsed result and at most
// one partial line. Oversized lines are skipped through the next newline.
type Diagnostics struct {
	mu   sync.Mutex
	line []byte
	skip bool
	last Info
}

func (d *Diagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		part, rest, complete := bytes.Cut(p, []byte{'\n'})
		if len(d.line)+len(part) > 16<<10 {
			d.skip = true
		}
		if !d.skip {
			d.line = append(d.line, part...)
			if complete {
				if info := ParseDiagnostic(string(d.line)); info.Health != "" {
					d.last = info
				}
			}
		}
		if complete {
			d.line, d.skip = d.line[:0], false
		}
		p = rest
	}
	return n, nil
}

// Info is called after the command has been reaped.
func (d *Diagnostics) Info() Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.skip && len(d.line) != 0 {
		if info := ParseDiagnostic(string(d.line)); info.Health != "" {
			return info
		}
	}
	return d.last
}

// Reset discards any line that straddles two turns of a warm process.
func (d *Diagnostics) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.skip = d.skip || len(d.line) > 0
	d.line = nil
	d.last = Info{}
}
