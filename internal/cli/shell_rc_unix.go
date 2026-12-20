//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	bashBegin = "# >>> zai bash >>>"
	bashEnd   = "# <<< zai bash <<<"
	bashInit  = bashBegin + "\n" + `function codex {
    command zai _codex "$@"
}
` + bashEnd + "\n"
	bashBlock = "\n" + bashInit // Keep the separator reversible even without a final newline.
	// Match the exact block written by codex-cli-manager's Bash installer.
	// A hand-edited wrapper or an alias must still stop the migration.
	pythonBashBlock = `
# >>> codex-cli-manager bash >>>
function codex {
    command codex-cli-manager codex "$@"
}
# <<< codex-cli-manager bash <<<
`
	pythonBashHint = "The codex function in ~/.bashrc uses codex-cli-manager. To switch it to ZAI, run zai enable bash --replace-codex-cli-manager."
)

var (
	shellConflict    = regexp.MustCompile(`(?m)^[ \t]*(?:function[ \t]+codex(?:[ \t(]|$)|codex[ \t]*\([ \t]*\)|alias[ \t]+(?:-[a-zA-Z]+[ \t]+)?['"]?codex=|(?:source|\.)[ \t]+<\((?:zai status (?:bash|shell) --init|codex-cli-manager shell init bash)\))`)
	errShellConflict = errors.New("another codex wrapper or alias exists in your shell startup file, review it before configuring ZAI")
	errShellMarkers  = errors.New("edited or duplicate ZAI markers, review the shell wrapper before retrying")
)

type shellStatus struct {
	Name      string `json:"name,omitempty"`
	Installed bool   `json:"installed"`
	Changed   bool   `json:"changed"`
	Conflict  string `json:"conflict,omitempty"`
}

// Login Bash reads only the first available profile. Do not shadow an
// existing .profile or source a user's entire .bashrc from a login shell.
func shellBlock(kind, launcher string) string {
	block := bashBlock
	switch kind {
	case "zsh":
		block = strings.ReplaceAll(block, "zai bash", "zai zsh")
	case "login":
		block = `
# >>> zai bash login >>>
if [ -n "${BASH_VERSION-}" ]; then
    case $- in
        *i*) codex() { command zai _codex "$@"; } ;;
    esac
fi
# <<< zai bash login <<<
`
	}
	return strings.Replace(block, "command zai ", "command "+launcher+" ", 1)
}

type shellFile struct {
	path, kind    string
	info          os.FileInfo
	before, after []byte
}

func (f *shellFile) plan(command, launcher string, replacePython bool) (shellStatus, error) {
	var err error
	f.before, f.info, err = readShellFile(f.path)
	if err != nil {
		return shellStatus{}, err
	}
	block := []byte(shellBlock(f.kind, launcher))
	if !bytes.Contains(f.before, block) {
		// Keep an existing PATH-based wrapper if the app was opened from
		// the desktop. The terminal may have a different PATH.
		for _, candidate := range []string{"zai", quotedExecutable()} {
			if candidate != "" && bytes.Contains(f.before, []byte(shellBlock(f.kind, candidate))) {
				block = []byte(shellBlock(f.kind, candidate))
				break
			}
		}
	}
	installed := bytes.Contains(f.before, block)
	remaining := bytes.Replace(f.before, block, []byte("\n"), 1)
	if bytes.Contains(remaining, []byte("# >>> zai ")) || bytes.Contains(remaining, []byte("# <<< zai ")) {
		return shellStatus{}, errShellMarkers
	}
	python := !installed && f.kind == "bash" && bytes.Contains(f.before, []byte(pythonBashBlock))
	if python {
		remaining = bytes.Replace(f.before, []byte(pythonBashBlock), []byte("\n"), 1)
	}
	if bytes.Contains(remaining, []byte("codex-cli-manager bash >>>")) ||
		bytes.Contains(remaining, []byte("codex-cli-manager bash <<<")) || shellConflict.Match(remaining) {
		return shellStatus{}, errShellConflict
	}
	if python {
		if command == "status" {
			return shellStatus{Conflict: "codex-cli-manager"}, nil
		}
		if command != "enable" || !replacePython {
			return shellStatus{}, errors.New(pythonBashHint)
		}
	}
	if command == "status" || installed == (command == "enable") {
		return shellStatus{Installed: installed}, nil
	}
	switch {
	case python:
		f.after = bytes.Replace(f.before, []byte(pythonBashBlock), block, 1)
	case command == "enable":
		if f.kind == "login" && sourcesBashRC.Match(f.before) {
			return shellStatus{}, nil
		}
		f.after = append(bytes.Clone(f.before), block...)
	default:
		f.after = bytes.Replace(f.before, block, nil, 1)
	}
	return shellStatus{Installed: !installed, Changed: true}, nil
}

// Never evaluate a user's startup scripts. Check every target before the
// first write, and leave the operation retryable after an interrupted update.
func configureShellFiles(ctx context.Context, name, command string, replacePython bool) (shellStatus, error) {
	var result shellStatus
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return result, errors.New("set HOME to an absolute path before configuring your shell")
	}
	if command != "status" {
		dir, err := os.Open(home)
		if err != nil {
			return result, errors.New("cannot open home directory for shell configuration")
		}
		defer dir.Close()
		if unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
			return result, errors.New("cannot lock home directory for shell configuration, retry later")
		}
	}
	files, err := shellFiles(home, name)
	if err != nil {
		return result, err
	}
	launcher, err := shellLauncher()
	if err != nil {
		return result, err
	}
	for i := range files {
		status, err := files[i].plan(command, launcher, replacePython)
		if err != nil {
			return shellStatus{}, err
		}
		if i == 0 {
			result = status
		} else if status.Changed {
			result.Changed = true
		}
	}
	for _, file := range files {
		if file.after != nil {
			if err := writeShellFile(ctx, file.path, file.info, file.before, file.after); err != nil {
				return shellStatus{}, err
			}
		}
	}
	return result, nil
}
