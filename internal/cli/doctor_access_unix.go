//go:build linux || darwin

package cli

import "golang.org/x/sys/unix"

func directoryAccess(path string) bool {
	return unix.Access(path, unix.R_OK|unix.W_OK|unix.X_OK) == nil
}
