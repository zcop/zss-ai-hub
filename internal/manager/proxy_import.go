package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxProxyImportBytes = 1 << 20
	maxProxyImportRows  = 4096
)

var (
	ErrProxyFile      = errors.New("cannot read proxy list file")
	ErrProxyListSize  = errors.New("proxy list exceeds 1 MiB or 4096 entries")
	ErrProxyListEmpty = errors.New("no proxy entries found")
	ErrProxySingle    = errors.New("expected a single proxy entry")
)

type ProxyImportOptions struct {
	Single        bool
	Name          string
	Scheme        string
	Pool          string
	Seats         int
	MaxConcurrent int
}

// The preview exposes only validated addresses and fixed error messages.
// Keep the exact configurations private so saving never re-reads a file.
type ProxyImport struct {
	Rows                     []ProxyImportRow
	New, Duplicates, Invalid int
	pending                  []ProxyConfig
}

type ProxyImportRow struct {
	Line           int
	Name, URL      string
	HasCredentials bool
	Problem        string
}

func (m *Manager) PreviewProxyFile(ctx context.Context, path string, opts ProxyImportOptions) (*ProxyImport, error) {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, ErrProxyFile
		}
		path = filepath.Join(home, path[2:])
	}
	// Avoid opening devices or waiting on a pipe in the dashboard worker.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrProxyFile
	}
	if info.Size() > MaxProxyImportBytes {
		return nil, ErrProxyListSize
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrProxyFile
	}
	defer file.Close()
	if opened, err := file.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, ErrProxyFile
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxProxyImportBytes+1))
	defer clear(data)
	if err != nil {
		return nil, ErrProxyFile
	}
	return m.PreviewProxyImport(ctx, data, opts)
}

func (m *Manager) PreviewProxyImport(ctx context.Context, data []byte, opts ProxyImportOptions) (*ProxyImport, error) {
	if len(data) > MaxProxyImportBytes {
		return nil, ErrProxyListSize
	}
	if opts.Name != "" && (!opts.Single || !profileName.MatchString(opts.Name)) {
		return nil, errInvalidProxyName
	}
	existing, err := m.ProxyEndpoints(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(existing))
	for _, proxy := range existing {
		names[proxy.Name] = true
	}
	preview := &ProxyImport{}
	var configs []ProxyConfig
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	for line := 1; len(data) > 0; line++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw := data
		if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
			end := data[i]
			raw, data = data[:i], data[i+1:]
			if end == '\r' {
				data = bytes.TrimPrefix(data, []byte{'\n'})
			}
		} else {
			data = nil
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || raw[0] == '#' {
			continue
		}
		if opts.Single && len(preview.Rows) != 0 {
			return nil, ErrProxySingle
		}
		if len(preview.Rows) >= maxProxyImportRows {
			return nil, ErrProxyListSize
		}
		row := ProxyImportRow{Line: line}
		config, err := ParseProxyLine(string(raw), opts.Scheme)
		if err != nil {
			row.Problem = err.Error()
			preview.Invalid++
		} else {
			config.Name = opts.Name
			config.Pool = opts.Pool
			config.Seats, config.MaxConcurrent = max(1, opts.Seats), opts.MaxConcurrent
			row.Name, row.URL, row.HasCredentials = config.Name, config.URL, config.CredentialsSet
			configs = append(configs, config)
		}
		preview.Rows = append(preview.Rows, row)
	}
	if len(preview.Rows) == 0 {
		return nil, ErrProxyListEmpty
	}
	if len(configs) == 0 {
		return preview, nil
	}
	conflicts, err := m.ProxyConflicts(ctx, configs)
	if err != nil {
		return nil, err
	}
	index, next := 0, 1
	for i := range preview.Rows {
		row := &preview.Rows[i]
		if row.Problem != "" {
			continue
		}
		if conflicts[index] {
			row.Problem = "Duplicate"
			preview.Duplicates++
		} else {
			for row.Name == "" {
				name := fmt.Sprintf("proxy-%03d", next)
				next++
				if !names[name] {
					row.Name = name
				}
			}
			configs[index].Name = row.Name
			preview.pending = append(preview.pending, configs[index])
		}
		index++
	}
	preview.New = len(preview.pending)
	return preview, nil
}

func (m *Manager) CommitProxyImport(ctx context.Context, preview *ProxyImport) error {
	if preview == nil || len(preview.pending) == 0 {
		return ErrProxyListEmpty
	}
	return m.AddProxies(ctx, preview.pending)
}
