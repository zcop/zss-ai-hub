package history

import "os"

func attach(m Mapping) error { return os.Symlink(m.Source, m.Target) }
func verify(m Mapping) bool {
	path, err := os.Readlink(m.Target)
	return err == nil && path == m.Source
}
