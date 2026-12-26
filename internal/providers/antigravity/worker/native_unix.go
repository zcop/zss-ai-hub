//go:build linux || darwin

package worker

import (
	"os/exec"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

func unixEnvironment(cmd *exec.Cmd, home, temp string) {
	path := "/usr/local/bin:/usr/bin:/bin"
	if runtime.GOOS == "darwin" {
		// Apple Silicon Homebrew installs command-line tools here. Keep the
		// worker free of the caller's PATH while retaining the normal system
		// locations used by AGY tools.
		path = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
	}
	cmd.Env = []string{
		"HOME=" + home, "LANG=C.UTF-8", "PATH=" + path, "DBUS_SESSION_BUS_ADDRESS=disabled:",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"XDG_RUNTIME_DIR=" + temp,
		"TMPDIR=" + temp, "TEMP=" + temp, "TMP=" + temp,
	}

}
func (p *nativeProcess) attach() error { return nil }

func (p *nativeProcess) killGroup() {
	p.killOnce.Do(func() { _ = unix.Kill(-p.pid, unix.SIGKILL) })
}
