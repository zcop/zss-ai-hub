//go:build !windows

package antigravity

import "os"

func protectHome(path string) error { return os.Chmod(path, 0700) }
