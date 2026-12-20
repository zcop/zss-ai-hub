//go:build linux || darwin

package diagnostics

import (
	"io"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	current  = "operations.jsonl"
	previous = "operations.jsonl.1"
)

func directory() string {
	// A monitor receives an explicit absolute ZAI_HOME even if its parent
	// used the platform default. Resolve the same directory in both cases.
	if root := os.Getenv("ZAI_HOME"); root != "" {
		config, err := os.UserConfigDir()
		abs, absErr := filepath.Abs(root)
		if absErr != nil {
			return ""
		}
		if err != nil || abs != filepath.Join(config, "zai") {
			return filepath.Join(abs, "logs")
		}
	}
	if root := os.Getenv("XDG_STATE_HOME"); runtime.GOOS == "linux" && filepath.IsAbs(root) {
		return filepath.Join(root, "zai")
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Logs", "zai")
	}
	return filepath.Join(home, ".local", "state", "zai")
}

// Use the private directory itself as a stable lock across renames. A busy
// logger is skipped, so a log write can never hold up another CLI command.
func lockDirectory(create bool) int {
	dir := directory()
	if dir == "" || create && os.MkdirAll(dir, 0o700) != nil {
		return -1
	}
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return -1
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0o077 != 0 ||
		unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		unix.Close(fd)
		return -1
	}
	return fd
}

func openLog(dir int, name string, flags int) (*os.File, int64) {
	fd, err := unix.Openat(dir, name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, 0
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || !privateLog(st) {
		unix.Close(fd)
		return nil, 0
	}
	return os.NewFile(uintptr(fd), name), st.Size
}

func privateLog(st unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Uid == uint32(os.Geteuid()) &&
		st.Nlink == 1 && st.Mode&0o077 == 0 && st.Size <= maxLogBytes
}

func appendLog(line []byte) bool {
	if len(line) > maxLogBytes {
		return false
	}
	dir := lockDirectory(true)
	if dir < 0 {
		return false
	}
	defer unix.Close(dir)
	const flags = unix.O_WRONLY | unix.O_APPEND | unix.O_CREAT
	file, size := openLog(dir, current, flags)
	if file == nil {
		return false
	}
	if size+int64(len(line)) > maxLogBytes {
		file.Close()
		var old unix.Stat_t
		if err := unix.Fstatat(dir, previous, &old, unix.AT_SYMLINK_NOFOLLOW); err != unix.ENOENT && (err != nil || !privateLog(old)) {
			return false
		}
		if unix.Renameat(dir, current, dir, previous) != nil {
			return false
		}
		file, _ = openLog(dir, current, flags|unix.O_EXCL)
		if file == nil {
			return false
		}
	}
	_, err := file.Write(line)
	return file.Close() == nil && err == nil
}

func readLogs() [][]byte {
	dir := lockDirectory(false)
	if dir < 0 {
		return nil
	}
	defer unix.Close(dir)
	var logs [][]byte
	for _, name := range []string{previous, current} {
		file, _ := openLog(dir, name, unix.O_RDONLY)
		if file == nil {
			continue
		}
		if data, err := io.ReadAll(io.LimitReader(file, maxLogBytes)); err == nil {
			logs = append(logs, data)
		}
		file.Close()
	}
	return logs
}
