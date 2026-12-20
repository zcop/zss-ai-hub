//go:build !linux && !darwin

package diagnostics

// File logging requires private directory ownership, no-follow and locks.
func appendLog([]byte) bool { return false }
func readLogs() [][]byte    { return nil }
