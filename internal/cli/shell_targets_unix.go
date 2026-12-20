//go:build linux || darwin

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"golang.org/x/sys/unix"
)

var sourcesBashRC = regexp.MustCompile(`(?m)(?:^|[;&|])[ \t]*(?:source|\.)[ \t]+["']?(?:~|\$HOME|\$\{HOME\})/\.bashrc(?:["' \t;]|$)`)

func shellFiles(home, name string) ([]shellFile, error) {
	if name == "zsh" {
		dir := home
		if custom := os.Getenv("ZDOTDIR"); custom != "" {
			// A working-directory-relative location could belong to a project.
			var stat unix.Stat_t
			if !filepath.IsAbs(custom) || unix.Lstat(custom, &stat) != nil ||
				stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0022 != 0 {
				return nil, errors.New("expected ZDOTDIR to be an absolute directory owned by you and writable only by you")
			}
			dir = custom
		}
		return []shellFile{{path: filepath.Join(dir, ".zshrc"), kind: "zsh"}}, nil
	}
	if name != "bash" {
		return nil, errors.New("unsupported shell")
	}
	files := []shellFile{{path: filepath.Join(home, ".bashrc"), kind: "bash"}}
	for _, file := range []string{".bash_profile", ".bash_login", ".profile"} {
		path := filepath.Join(home, file)
		if _, err := os.Lstat(path); err == nil || file == ".profile" {
			return append(files, shellFile{path: path, kind: "login"}), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, errShellFile
		}
	}
	return files, nil
}
