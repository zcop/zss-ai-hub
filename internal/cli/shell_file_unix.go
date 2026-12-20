//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

var errShellFile = errors.New("expected a regular shell startup file owned by you with no links")

func readShellFile(path string) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, errShellFile
	}
	defer f.Close()
	info, err := f.Stat()
	var stat unix.Stat_t
	if err != nil || !info.Mode().IsRegular() || unix.Fstat(int(f.Fd()), &stat) != nil ||
		stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return nil, nil, errShellFile
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, errShellFile
	}
	return raw, info, nil
}

func writeShellFile(ctx context.Context, path string, info os.FileInfo, before, after []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".zai-shell-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(after); err == nil && info != nil {
		err = file.Chmod(info.Mode())
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	// An editor does not participate in our lock. Recheck both file identity
	// and contents before replacing the old version.
	current, other, err := readShellFile(path)
	if err != nil || !bytes.Equal(before, current) || (info == nil) != (other == nil) ||
		info != nil && (!os.SameFile(info, other) || info.Mode() != other.Mode()) {
		return errors.New("shell startup file changed while configuring ZAI, retry the command")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if info == nil {
		// Avoid replacing an editor's new file between the check and commit.
		return os.Link(file.Name(), path)
	}
	return os.Rename(file.Name(), path)
}
