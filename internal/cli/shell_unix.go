//go:build linux || darwin

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
)

func defaultShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return filepath.Base(shell)
	}
	if runtime.GOOS == "darwin" {
		return "zsh"
	}
	return "bash"
}

// Shell setup is a first-launch operation. A failed or unavailable shell
// must never prevent the operator from using the manager.
func setupShellOnStart(ctx context.Context, m *manager.Manager) string {
	name := defaultShell()
	if name != "bash" && name != "zsh" {
		return "Shell integration supports Bash and Zsh."
	}
	var result shellStatus
	missingCodex := false
	err := m.ConfigureShell(ctx, name, true, true, func() error {
		_, lookupErr := exec.LookPath("codex")
		missingCodex = lookupErr != nil
		var err error
		result, err = configureShellFiles(ctx, name, "enable", true)
		return err
	})
	var notice string
	switch {
	case errors.Is(err, errShellConflict), errors.Is(err, errShellMarkers):
		notice = "Custom codex wrapper kept. Check zai status shell."
	case err != nil:
		notice = "Shell setup failed. Check zai status shell."
	case missingCodex:
		notice = "Shell ready. Codex must be on your terminal PATH."
	case result.Changed:
		notice = "ZAI linked to codex. Open a new terminal."
	}
	if agy := setupAGYShellOnStart(ctx, m); agy != "" {
		if notice != "" {
			notice += "\n"
		}
		notice += agy
	}
	return notice
}

// A desktop launcher may find its sibling CLI outside the shell's PATH.
// Quote it as one literal word, never as shell source or a command string.
func shellLauncher() (string, error) {
	if _, err := exec.LookPath("zai"); err == nil {
		return "zai", nil
	}
	if launcher := quotedExecutable(); launcher != "" {
		return launcher, nil
	}
	return "", errors.New("cannot determine the ZAI executable path")
}

func quotedExecutable() string {
	path, err := os.Executable()
	if err != nil || !filepath.IsAbs(path) || strings.ContainsAny(path, "\n\r") {
		return ""
	}
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

func shellCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	args, asJSON := splitJSON(args)
	printInit := command == "status" && len(args) == 2 && args[1] == "--init"
	replacePython := command == "enable" && len(args) == 2 && args[1] == "--replace-codex-cli-manager"
	if (len(args) != 1 && !printInit && !replacePython) || (args[0] != "bash" && args[0] != "shell") {
		return errors.New("usage: zai enable shell [--replace-codex-cli-manager], zai disable shell or zai status shell [--init], each with optional --json")
	}
	target, name := args[0], args[0]
	if target == "shell" {
		name = defaultShell()
		if name != "bash" && name != "zsh" {
			return errors.New("automatic shell integration supports Bash and Zsh")
		}
	}
	if printInit {
		launcher, err := shellLauncher()
		if err != nil {
			return err
		}
		init := strings.TrimPrefix(shellBlock(name, launcher), "\n")
		if asJSON {
			return json.NewEncoder(terminal.Out).Encode(map[string]any{target: map[string]string{"init": init}})
		}
		_, err = io.WriteString(terminal.Out, init)
		return err
	}

	var result shellStatus
	edit := func() error {
		var err error
		result, err = configureShellFiles(ctx, name, command, replacePython)
		return err
	}
	if command == "status" {
		if err := edit(); err != nil {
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
		if err := m.ConfigureShell(ctx, name, false, command == "enable", edit); err != nil {
			return err
		}
	}
	if asJSON {
		if target == "shell" {
			result.Name = name
		}
		return json.NewEncoder(terminal.Out).Encode(map[string]any{target: result})
	}
	label := "Bash"
	if name == "zsh" {
		label = "Zsh"
	}
	message := label + " wrapper absent"
	if result.Conflict == "codex-cli-manager" {
		message = pythonBashHint
	} else if result.Installed {
		message = label + " wrapper installed"
	}
	if result.Changed && result.Installed {
		message += "\nOpen a new terminal or run source <(zai status " + target + " --init)."
	} else if result.Changed {
		message += "\nRun unset -f codex to remove the function from this shell."
	}
	_, err := fmt.Fprintln(terminal.Out, message)
	return err
}
