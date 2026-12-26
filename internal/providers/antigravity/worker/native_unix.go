//go:build linux || darwin

package worker

import (
	"golang.org/x/sys/unix"
	"os/exec"
	"path/filepath"
)

func unixEnvironment(cmd *exec.Cmd, home string) {
	cmd.Env = []string{
		"HOME=" + home, "LANG=C.UTF-8", "PATH=/usr/local/bin:/usr/bin:/bin", "DBUS_SESSION_BUS_ADDRESS=disabled:",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"TMPDIR=" + filepath.Join(home, ".tmp"),
	}

}
func (p *nativeProcess) attach() error { return nil }

func (p *nativeProcess) killGroup() {
	p.killOnce.Do(func() { _ = unix.Kill(-p.pid, unix.SIGKILL) })
}
