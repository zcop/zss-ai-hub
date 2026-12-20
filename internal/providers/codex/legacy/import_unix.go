//go:build linux || darwin

package legacy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"zss.local/zai/internal/manager"
)

// The Python manager coordinates transactions and background services with
// flock. Hold existing leases for the duration without creating source files.
func ImportManager(ctx context.Context, m *manager.Manager, root string, apply, policy bool) (Report, error) {
	var empty Report
	absolute, err := filepath.Abs(root)
	if err != nil {
		return empty, err
	}
	root, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return empty, errors.New("cannot open the Python manager directory")
	}
	home, err := m.DefaultHome()
	if err != nil {
		return empty, err
	}
	if live, err := filepath.EvalSymlinks(home); err == nil {
		if rel, err := filepath.Rel(root, live); err == nil && filepath.IsLocal(rel) {
			return empty, errors.New("use a working CODEX_HOME outside Python manager storage")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	if apply {
		locks := []string{"manager.lock", "monitor.lock", "runtime/relay/startup.lock", "runtime/relay/lock", "proxy/proxy.lock"}
		// Foreground Python sessions use independent runtime/relay-*.json
		// leases. An unlocked stale record is harmless.
		files, err := os.ReadDir(filepath.Join(root, "runtime"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return empty, errors.New("cannot inspect Python relay sessions")
		}
		for _, f := range files {
			if strings.HasPrefix(f.Name(), "relay-") && strings.HasSuffix(f.Name(), ".json") {
				locks = append(locks, filepath.Join("runtime", f.Name()))
			}
		}
		for _, lock := range locks {
			path := filepath.Join(root, lock)
			f, e := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
			if errors.Is(e, os.ErrNotExist) {
				continue
			}
			if e != nil {
				return empty, errors.New("cannot inspect Python manager locks")
			}
			defer f.Close()
			info, e := f.Stat()
			if e != nil || !info.Mode().IsRegular() || unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB) != nil {
				return empty, errors.New("Python manager or service busy, stop it before importing")
			}
		}
	}
	state, err := readLegacy(root)
	if err != nil {
		return empty, err
	}
	sources, err := state.sources(root)
	if err != nil {
		return empty, err
	}
	var settings *manager.SwitchPolicy
	if policy {
		p := state.policy()
		settings = &p
	}
	batch, err := m.ImportBatch(ctx, sources, settings, apply)
	report := Report{ImportReport: batch}
	if state.Backend == "keyring" {
		report.SourceCredentialBackend = state.Backend
	}
	return report, err
}
