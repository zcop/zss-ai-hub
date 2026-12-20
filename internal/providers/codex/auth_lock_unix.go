//go:build linux || darwin

package codex

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Codex uses File::lock on auth.lock for the complete read/modify/write.
// Keep that same inode and lock it only during the local swap. Closing the
// returned file releases the advisory lock even on an error path.
func (Adapter) LockCredentials(home string) (io.Closer, error) {
	path := filepath.Join(home, "auth.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, errors.New("cannot open the Codex credential lock")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("invalid Codex credential lock")
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("cannot acquire the Codex credential lock, retry after Codex finishes updating the login")
	}
	return f, nil
}
