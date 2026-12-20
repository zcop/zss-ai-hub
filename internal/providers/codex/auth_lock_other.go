//go:build !linux && !darwin

package codex

import (
	"errors"
	"io"
)

func (Adapter) LockCredentials(home string) (io.Closer, error) {
	return nil, errors.New("Codex credential locking is unsupported on this platform")
}
