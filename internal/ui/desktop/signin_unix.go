//go:build linux || darwin

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func signInCommand(ctx context.Context, executable string, args []string) ([]byte, error) {
	if len(args) < 3 || (args[0] != "login" && args[0] != "relogin") {
		return nil, errors.New("invalid sign-in command")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	in, prompt := os.Stdin, os.Stderr
	if !isTerminal(in) || !isTerminal(prompt) {
		tty, cleanup, err := signInTerminal(ctx)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		in, prompt = tty, tty
	}
	// Keep the CLI a direct child with the dashboard's environment. Only
	// prompts and user input go to the terminal. JSON never goes to disk.
	cmd := exec.CommandContext(ctx, executable, append(args, "--json")...)
	cmd.Stdin, cmd.Stderr = in, prompt
	var stdout output
	cmd.Stdout = &stdout
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("sign-in did not complete")
	}
	if !json.Valid(stdout.data.Bytes()) {
		return nil, errors.New("sign-in did not complete")
	}
	return stdout.data.Bytes(), nil
}

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}

// The terminal owns its PTY. Publish only its device path in a fresh private
// directory. No provider commands, URLs or credentials enter the script.
const terminalScript = `#!/bin/sh
cd "$(dirname "$0")" || exit 1
test -t 0 && tty > device.tmp && mv device.tmp device || exit 1
while test -f signin.command && kill -0 %d 2>/dev/null; do sleep 1; done
`

func signInTerminal(ctx context.Context) (*os.File, func(), error) {
	dir, err := os.MkdirTemp("", "zai-terminal-")
	if err != nil {
		return nil, nil, errNoSignInTerminal
	}
	defer func() {
		if dir != "" {
			os.RemoveAll(dir)
		}
	}()
	script := filepath.Join(dir, "signin.command")
	if err := os.WriteFile(script, []byte(fmt.Sprintf(terminalScript, os.Getpid())), 0700); err != nil {
		return nil, nil, errNoSignInTerminal
	}
	launcher := terminalCommand(ctx, script)
	if launcher == nil || launcher.Start() != nil {
		return nil, nil, errNoSignInTerminal
	}
	done := make(chan error, 1)
	go func() { done <- launcher.Wait() }()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-timeout.C:
			return nil, nil, errNoSignInTerminal
		case err := <-done:
			// Some launchers exit as soon as they hand off the window.
			if err != nil {
				return nil, nil, errNoSignInTerminal
			}
		case <-tick.C:
			raw, err := os.ReadFile(filepath.Join(dir, "device"))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			path := filepath.Clean(strings.TrimSpace(string(raw)))
			if err != nil || !strings.HasPrefix(path, "/dev/") {
				return nil, nil, errNoSignInTerminal
			}
			tty, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
			if err != nil {
				return nil, nil, errNoSignInTerminal
			}
			if !isTerminal(tty) {
				tty.Close()
				return nil, nil, errNoSignInTerminal
			}
			temp := dir
			dir = ""
			return tty, func() {
				tty.Close()
				os.RemoveAll(temp)
			}, nil
		}
	}
}
