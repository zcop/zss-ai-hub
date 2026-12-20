//go:build unix

package codex

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func ownedByUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

// Codex 0.178+ can publish a symlink to a shorter, per-user socket under
// /tmp. Only follow the exact alias for this particular advertised path.
func daemonSocket(home string) (string, os.FileInfo, error) {
	dir := filepath.Join(home, "app-server-control")
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil || !info.IsDir() || !ownedByUser(info) {
		return "", nil, errDaemonSocket
	}
	path := filepath.Join(dir, "app-server-control.sock")
	info, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil || !ownedByUser(info) {
		return "", nil, errDaemonSocket
	}
	if info.Mode()&os.ModeSymlink != 0 {
		path, err = protectedSocket(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, nil
		}
		if err != nil {
			return "", nil, errDaemonSocket
		}
		info, err = os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, nil
		}
	}
	if err != nil || !ownedByUser(info) || info.Mode()&os.ModeSocket == 0 {
		return "", nil, errDaemonSocket
	}
	return path, info, nil
}

func protectedSocket(path string) (string, error) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", errDaemonSocket
	}
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		return "", errDaemonSocket
	}
	private := filepath.Join(tmp, fmt.Sprintf("codex-daemon-%d", os.Geteuid()))
	hash := sha256.Sum256([]byte(filepath.Join(dir, filepath.Base(path))))
	expected := filepath.Join(private, fmt.Sprintf("%x", hash))
	target, err := os.Readlink(path)
	if err != nil || target != expected {
		return "", errDaemonSocket
	}
	parent, err := os.Lstat(private)
	if err != nil {
		return "", err
	}
	if !parent.IsDir() || !ownedByUser(parent) || parent.Mode().Perm() != 0o700 {
		return "", errDaemonSocket
	}
	return expected, nil
}
