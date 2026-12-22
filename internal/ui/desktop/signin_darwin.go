package desktop

import (
	"context"
	"os/exec"
)

func terminalCommand(ctx context.Context, script string) *exec.Cmd {
	return exec.CommandContext(ctx, "/usr/bin/open", "-a", "Terminal", script)
}
