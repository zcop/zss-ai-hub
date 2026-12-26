//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
)

const (
	agyBegin = "# >>> zai agy >>>"
	agyEnd   = "# <<< zai agy <<<"
)

var agyShellConflict = regexp.MustCompile(`(?m)^[ \t]*(?:function[ \t]+agy(?:[ \t(]|$)|agy[ \t]*\([ \t]*\)|alias[ \t]+(?:-[a-zA-Z]+[ \t]+)?['"]?agy=|(?:source|\.)[ \t]+<\([^\n]*agy[^\n]*\))`)

type agyShellStatus struct {
	Installed bool `json:"installed"`
	Changed   bool `json:"changed"`
}

func setupAGYShellOnStart(ctx context.Context, m *manager.Manager) string {
	if _, err := exec.LookPath("agy"); err != nil {
		return ""
	}
	name := defaultShell()
	if name != "bash" && name != "zsh" {
		return "AGY shell integration supports Bash and Zsh."
	}
	var state agyShellStatus
	_, err := m.ConfigureShellIntegration(ctx, "shell.agy."+name+".enabled", true, true, func() error {
		var editErr error
		state, editErr = configureAGYShellFiles(ctx, name, "enable")
		return editErr
	})
	if err != nil {
		return "AGY shell setup failed. Check zai status agy-shell."
	}
	if state.Changed {
		return "ZAI linked the native AGY frontend. Open a new terminal."
	}
	return ""
}

func agyShellCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	args, asJSON := splitJSON(args)
	if len(args) > 0 && args[0] == "agy-shell" {
		args = args[1:]
	}
	if len(args) != 0 {
		return errors.New("usage: zai enable|disable|status agy-shell [--json]")
	}
	if command == "enable" {
		if path, err := exec.LookPath("agy"); err != nil || path == "" {
			return errors.New("cannot find the native agy command on PATH")
		}
	}
	name := defaultShell()
	var state agyShellStatus
	var err error
	if command == "status" {
		state, err = configureAGYShellFiles(ctx, name, command)
		if err != nil {
			return err
		}
	} else {
		root, err := managerRoot()
		if err != nil {
			return err
		}
		m, err := manager.New(root, codex.Adapter{})
		if err != nil {
			return err
		}
		defer m.Close()
		_, err = m.ConfigureShellIntegration(ctx, "shell.agy."+name+".enabled", false, command == "enable", func() error {
			var editErr error
			state, editErr = configureAGYShellFiles(ctx, name, command)
			return editErr
		})
		if err != nil {
			return err
		}
	}
	if asJSON {
		return json.NewEncoder(terminal.Out).Encode(map[string]any{"agy_shell": state})
	}
	message := "AGY wrapper absent"
	if state.Installed {
		message = "AGY wrapper installed"
	}
	if state.Changed {
		message += "\nOpen a new terminal."
	}
	_, err = fmt.Fprintln(terminal.Out, message)
	return err
}

func agyShellBlock(kind string, launcher string) string {
	// .profile may be sourced by a POSIX shell such as dash. Keep its
	// function declaration POSIX-compatible, while retaining the existing
	// Bash/Zsh form in interactive rc files.
	function := "function agy {"
	if kind == "login" {
		function = "agy() {"
	}
	block := "\n" + agyBegin + "\n" + function + `
    case "${1-}" in
        login|logout|models|usage|agent|agents|agentview|acp|changelog|conversations|help|install|mcp|plugin|plugins|remote-control|server|update|mic-serve|--help|-h|--version)
            command agy "$@"
            ;;
        *)
            command zai _agy-native "$@"
            ;;
    esac
}
` + agyEnd + "\n"
	return strings.Replace(block, "command zai _agy-native", "command "+launcher+" _agy-native", 1)
}

func configureAGYShellFiles(ctx context.Context, name, command string) (agyShellStatus, error) {
	if name != "bash" && name != "zsh" {
		return agyShellStatus{}, errors.New("automatic AGY shell integration supports Bash and Zsh")
	}
	if command != "enable" && command != "disable" && command != "status" {
		return agyShellStatus{}, errors.New("invalid AGY shell action")
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return agyShellStatus{}, errors.New("set HOME to an absolute path before configuring the AGY shell")
	}
	dir, err := os.Open(home)
	if err != nil {
		return agyShellStatus{}, errors.New("cannot open home directory for AGY shell configuration")
	}
	defer dir.Close()
	if command != "status" && unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return agyShellStatus{}, errors.New("cannot lock home directory for AGY shell configuration, retry later")
	}
	files, err := shellFiles(home, name)
	if err != nil {
		return agyShellStatus{}, err
	}
	launcher, err := shellLauncher()
	if err != nil {
		return agyShellStatus{}, err
	}
	launchers := []string{launcher, "zai", quotedExecutable()}
	seenLaunchers := make(map[string]struct{}, len(launchers))
	uniqueLaunchers := launchers[:0]
	for _, candidate := range launchers {
		if candidate == "" {
			continue
		}
		if _, exists := seenLaunchers[candidate]; exists {
			continue
		}
		seenLaunchers[candidate] = struct{}{}
		uniqueLaunchers = append(uniqueLaunchers, candidate)
	}
	var result agyShellStatus
	for i := range files {
		contents, info, err := readShellFile(files[i].path)
		if err != nil {
			return agyShellStatus{}, err
		}
		var installedBlock []byte
		for _, candidate := range uniqueLaunchers {
			block := []byte(agyShellBlock(files[i].kind, candidate))
			if bytes.Contains(contents, block) {
				installedBlock = block
				break
			}
		}
		if bytes.Contains(contents, []byte(agyBegin)) || bytes.Contains(contents, []byte(agyEnd)) {
			if installedBlock == nil || bytes.Count(contents, []byte(agyBegin)) != 1 || bytes.Count(contents, []byte(agyEnd)) != 1 {
				return agyShellStatus{}, errors.New("edited or duplicate ZAI AGY markers, review the shell wrapper")
			}
		}
		installed := installedBlock != nil
		if !installed && agyShellConflict.Match(contents) {
			return agyShellStatus{}, errors.New("another AGY wrapper or alias exists in your shell startup file, review it before configuring ZAI")
		}
		if i == 0 {
			result.Installed = installed
		}
		if command == "status" || installed == (command == "enable") {
			continue
		}
		var updated []byte
		if command == "enable" {
			updated = append(bytes.Clone(contents), []byte(agyShellBlock(files[i].kind, launcher))...)
		} else {
			updated = bytes.Replace(contents, installedBlock, nil, 1)
		}
		files[i].info = info
		files[i].before = contents
		files[i].after = updated
		result.Changed = true
		if i == 0 {
			result.Installed = command == "enable"
		}
	}
	for _, file := range files {
		if file.after == nil {
			continue
		}
		if err := writeShellFile(ctx, file.path, file.info, file.before, file.after); err != nil {
			return agyShellStatus{}, err
		}
	}
	return result, nil
}
