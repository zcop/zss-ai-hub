package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

func Run(ctx context.Context) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return err
	}
	cli := filepath.Join(filepath.Dir(binary), "zai")
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	if info, err := os.Stat(cli); err != nil || !info.Mode().IsRegular() {
		return errors.New("install zai.exe beside zai-desktop.exe")
	}
	return runDesktop(ctx, cli)
}
