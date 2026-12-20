//go:build !unix

package codex

import (
	"errors"
	"os"
)

func daemonSocket(string) (string, os.FileInfo, error) {
	return "", nil, errors.New("Codex daemon coordination is unsupported on this platform")
}
