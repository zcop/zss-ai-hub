package cli

import (
	"context"
	"errors"
	"io"
	"os"

	"zss.local/zai/internal/manager"
)

// Only the Windows desktop starts an interactive sign-in with a control pipe
// on stdin. The provider gets the new console. Stdout stays reserved for JSON.
func signInCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	if os.Getenv("ZAI_DESKTOP_SIGNIN") != "1" || len(args) < 3 || args[len(args)-1] != "--json" {
		return providerCommand(ctx, command, args, terminal)
	}
	os.Unsetenv("ZAI_DESKTOP_SIGNIN")
	var ready [1]byte
	if _, err := io.ReadFull(terminal.In, ready[:]); err != nil || ready[0] != 1 {
		return context.Canceled
	}
	input, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return errors.New("cannot open sign-in console input")
	}
	defer input.Close()
	prompt, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return errors.New("cannot open sign-in console output")
	}
	defer prompt.Close()

	// Closing the control pipe cancels through the manager first, so staging
	// cleanup runs even if a user cancels from the desktop during a prompt.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	control := terminal.In
	go func() {
		var stop [1]byte
		_, _ = control.Read(stop[:])
		cancel()
	}()
	terminal.In, terminal.Err = input, prompt
	return providerCommand(ctx, command, args, terminal)
}
