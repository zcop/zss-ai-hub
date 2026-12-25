package worker

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// NativeExecutable locates the CLI used by private workers, probes and login.
// Windows PATH can put ZAI's agy.cmd ahead of the real CLI. Even a lookup
// with an extension may append PATHEXT, so check the resolved name as well.
func NativeExecutable() (string, error) {
	name := "agy"
	if runtime.GOOS == "windows" {
		name = "agy.exe"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), name) {
		return "", exec.ErrNotFound
	}
	return path, nil
}
