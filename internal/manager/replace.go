package manager

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// Write beside the target to keep the rename on one filesystem. The file
// remains private throughout and the original stays intact until publication.
func replaceFile(path string, contents []byte, beforeRename func() error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".zai-auth-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(contents); err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := beforeRename(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Called with the provider lock held. Don't undo an external writer's login.
func restoreCredential(path string, published, previous []byte) error {
	ours := func() error {
		current, err := readCredentialFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, published) {
			return errConcurrentChange
		}
		return nil
	}
	if previous != nil {
		return replaceFile(path, previous, ours)
	}
	if err := ours(); err != nil {
		return err
	}
	return os.Remove(path)
}
