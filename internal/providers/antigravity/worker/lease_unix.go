//go:build linux || darwin

package worker

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const leaseDirectory = "agy-workers"

var errLease = errors.New("cannot acquire a private Antigravity worker lock")

// Open relative to verified directories. Never unlink the empty lock file.
// Another process may already have a descriptor for the same inode.
func openLease(root, name string, exclusive bool, busy error) (io.Closer, error) {
	if !filepath.IsAbs(root) {
		return nil, errLease
	}
	const dirs = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	parent, err := unix.Open(root, dirs, 0)
	if err != nil {
		return nil, errLease
	}
	defer unix.Close(parent)
	var st unix.Stat_t
	uid := uint32(os.Geteuid())
	if unix.Fstat(parent, &st) != nil || st.Uid != uid || st.Mode&0o022 != 0 {
		return nil, errLease
	}
	if err := unix.Mkdirat(parent, leaseDirectory, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return nil, errLease
	}
	dir, err := unix.Openat(parent, leaseDirectory, dirs, 0)
	if err != nil {
		return nil, errLease
	}
	defer unix.Close(dir)
	if unix.Fstat(dir, &st) != nil || st.Uid != uid || st.Mode&0o077 != 0 {
		return nil, errLease
	}
	const flags = unix.O_CREAT | unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY
	fd, err := unix.Openat(dir, name, flags, 0o600)
	if err != nil {
		return nil, errLease
	}
	if unix.Fstat(fd, &st) != nil || st.Uid != uid || st.Mode&0o077 != 0 ||
		st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		unix.Close(fd)
		return nil, errLease
	}
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	if err := unix.Flock(fd, mode|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, busy
		}
		return nil, errLease
	}
	return os.NewFile(uintptr(fd), "Antigravity worker lock"), nil
}
