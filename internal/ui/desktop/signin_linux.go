package desktop

import (
	"context"
	"os/exec"
)

// Terminal emulators have different argument separators. Pass the fixed
// launcher script as an argument, never as interpolated shell source.
func terminalCommand(ctx context.Context, script string) *exec.Cmd {
	for _, terminal := range []struct{ name, separator string }{
		{"x-terminal-emulator", "-e"}, {"gnome-terminal", "--"},
		{"konsole", "-e"}, {"xfce4-terminal", "-x"}, {"xterm", "-e"},
	} {
		if path, err := exec.LookPath(terminal.name); err == nil {
			return exec.CommandContext(ctx, path, terminal.separator, "/bin/sh", script)
		}
	}
	return nil
}
