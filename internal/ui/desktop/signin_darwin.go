//go:build darwin && cgo

package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"
)

// Browser sign-in works without a terminal. Device-code and pasted flows use
// the desktop process's standard terminal when one is attached.
func signInCommand(ctx context.Context, executable string, args []string) ([]byte, error) {
	if len(args) < 3 || (args[0] != "login" && args[0] != "relogin") {
		return nil, errors.New("invalid sign-in command")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, append(args, "--json")...)
	configureCommand(cmd)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("sign-in did not complete")
	}
	if !json.Valid(stdout.Bytes()) {
		return nil, errors.New("sign-in did not complete")
	}
	return stdout.Bytes(), nil
}
