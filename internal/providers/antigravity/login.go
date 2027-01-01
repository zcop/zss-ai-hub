package antigravity

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity/failure"
	"zss.local/zai/internal/providers/antigravity/worker"
)

var ErrMissingCLI = errors.New("cannot find the Antigravity CLI")

var _ provider.SignIn = Adapter{}

// Login gives the native CLI exclusive use of the caller's terminal. Only
// the validated login files leave this disposable home. Browser callbacks,
// authorization codes and provider output never enter dashboard state.
func (a Adapter) Login(ctx context.Context, home string, noBrowser bool, t provider.Terminal) error {
	binary, err := worker.NativeExecutable()
	if err != nil {
		return ErrMissingCLI
	}
	if err = protectHome(home); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(home, ".login-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	args := []string{"login"}
	if noBrowser {
		args = append(args, "--no-browser")
	}
	var diagnostics failure.Diagnostics
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = scratch
	cmd.Stdin, cmd.Stdout = t.In, t.Out
	if t.Err != nil {
		cmd.Stderr = io.MultiWriter(t.Err, &diagnostics)
	} else {
		cmd.Stderr = &diagnostics
	}
	cmd.Env = privateEnvironment(scratch)
	for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if diagnostics.Info().Health == "ineligible" {
			return errors.New("Google account is not eligible for Antigravity in its current location")
		}
		return errors.New("Antigravity sign-in did not complete")
	}
	return a.StageWorkerHome(ctx, home, filepath.Join(scratch, ".gemini"))
}
