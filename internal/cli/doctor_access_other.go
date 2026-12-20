//go:build !linux && !darwin

package cli

import "os"

// Portable Go can check whether the directory opens without testing writes.
func directoryAccess(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	return f.Close() == nil
}
