// Package history maps a real conversation directory into a worker home.
// It never copies or recursively deletes history.
package history

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var ErrMapping = errors.New("shared history is missing, unsafe or points to a different directory")

type Mapping struct{ Source, Target string }

func same(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Require plain, absolute directories. In particular, never create a missing
// source while verifying a previously configured mapping.
func directory(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || !same(real, path) {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && (runtime.GOOS == "windows" || st.Mode().Perm()&0022 == 0)
}

func (m Mapping) valid() bool {
	if !directory(m.Source) || !directory(filepath.Dir(m.Target)) || filepath.Clean(m.Target) != m.Target {
		return false
	}
	for _, pair := range [][2]string{{m.Source, m.Target}, {m.Target, m.Source}} {
		if rel, err := filepath.Rel(pair[0], pair[1]); err == nil && filepath.IsLocal(rel) {
			return false
		}
	}
	return true
}

// Attach only creates a new destination. Never cover an existing directory.
func (m Mapping) Attach() error {
	if !m.valid() {
		return ErrMapping
	}
	if err := attach(m); err != nil {
		return err
	}
	return m.Verify()
}

func (m Mapping) Verify() error {
	if !m.valid() || !verify(m) {
		return ErrMapping
	}
	return nil
}

// Detach removes only a verified link or empty mount point. The caller
// must own the worker lifetime. Soft removal retains the mapping for restore.
func (m Mapping) Detach() error {
	if err := m.Verify(); err != nil {
		return err
	}
	return os.Remove(m.Target)
}

func (m Mapping) Command(binary string, args []string) (*exec.Cmd, error) {
	if err := m.Verify(); err != nil {
		return nil, err
	}
	return command(m, binary, args)
}
