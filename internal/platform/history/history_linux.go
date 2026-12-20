package history

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// A missing marker must not turn this placeholder into writable private history.
func attach(m Mapping) error { return os.Mkdir(m.Target, 0500) }

func verify(m Mapping) bool {
	if !directory(m.Target) {
		return false
	}
	dir, err := os.Open(m.Target)
	if err != nil {
		return false
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	return err == io.EOF
}

// Preserve the original workspace and tool paths. This namespace provides
// a temporary mount, not filesystem or network confinement.
func command(m Mapping, binary string, args []string) (*exec.Cmd, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil || !filepath.IsAbs(bwrap) {
		return nil, errors.New("shared AGY history on Linux requires Bubblewrap (bwrap)")
	}
	flags := []string{"--die-with-parent", "--dev-bind", "/", "/", "--bind", m.Source, m.Target, "--", binary}
	return exec.Command(bwrap, append(flags, args...)...), nil
}
