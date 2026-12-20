package manager

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"zss.local/zai/internal/manager/provider"
)

type credentialChanges struct {
	locks     map[string]io.Closer
	undo      []func() error
	created   string
	pending   string
	committed bool
}

func (c *credentialChanges) lock(adapter provider.CredentialLocker, home string) error {
	if c.locks == nil {
		c.locks = make(map[string]io.Closer)
	}
	if c.locks[home] != nil {
		return errors.New("working home and profile storage overlap")
	}
	lock, err := adapter.LockCredentials(home)
	if err != nil {
		return switchBlocked(err)
	}
	c.locks[home] = lock
	if err := adapter.CheckPaused(home); err != nil {
		return switchBlocked(err)
	}
	return nil
}

func (c *credentialChanges) checkPaused(adapter provider.CredentialLocker) error {
	for home := range c.locks {
		if err := adapter.CheckPaused(home); err != nil {
			return switchBlocked(err)
		}
	}
	return nil
}

func (c *credentialChanges) write(path string, previous, replacement []byte, guard func() error) error {
	if bytes.Equal(previous, replacement) {
		return guard()
	}
	if err := replaceFile(path, replacement, guard); err != nil {
		return err
	}
	c.undo = append(c.undo, func() error { return restoreCredential(path, replacement, previous) })
	check, err := readCredentialFile(path)
	if err != nil || !bytes.Equal(check, replacement) {
		return errors.New("could not verify the saved credential")
	}
	return nil
}

func (c *credentialChanges) finish(result error) error {
	defer func() {
		for _, lock := range c.locks {
			lock.Close()
		}
	}()
	if !c.committed {
		if err := c.rollback(); err != nil {
			return errors.Join(result, err)
		}
	}
	if c.pending != "" {
		if err := clearPendingSwitch(c.pending); err != nil {
			return errors.Join(result, err)
		}
	}
	return result
}

func (c *credentialChanges) rollback() error {
	undo := c.undo
	c.undo = nil
	for i := len(undo) - 1; i >= 0; i-- {
		if err := undo[i](); err != nil {
			// Preserve any outgoing backup when live rollback is uncertain.
			c.created = ""
			return fmt.Errorf("credential restoration failed, check the working and saved logins before retrying: %w", err)
		}
	}
	if c.created != "" {
		dir := c.created
		c.created = ""
		return os.RemoveAll(dir)
	}
	return nil
}
