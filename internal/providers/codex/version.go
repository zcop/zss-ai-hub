package codex

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// Version checks the installed executable without exposing the caller's
// credentials or forwarding arbitrary subprocess output to diagnostics.
func (Adapter) Version(ctx context.Context) (string, error) {
	home, err := os.MkdirTemp("", "zai-doctor-")
	if err != nil {
		return "", errors.New("cannot create an isolated Codex test home")
	}
	defer os.RemoveAll(home)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd, err := isolatedCommand(ctx, home, "--version")
	if err != nil {
		return "", err
	}
	var output versionOutput
	cmd.Stdout = &output
	cmd.WaitDelay = 500 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errors.New("Codex version check interrupted or timed out")
		}
		return "", errors.New("Codex version check failed")
	}
	match := codexVersion.FindStringSubmatch(strings.TrimSpace(string(output)))
	if match == nil {
		return "", errors.New("unrecognized Codex version output")
	}
	return match[1], nil
}

var codexVersion = regexp.MustCompile(`(?i)^codex(?:-cli)?[ \t]+([0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5})(?:[-+][A-Za-z0-9.-]{1,48})?$`)

type versionOutput []byte

func (v *versionOutput) Write(p []byte) (int, error) {
	if len(*v)+len(p) > 128 {
		return 0, io.ErrShortWrite
	}
	*v = append(*v, p...)
	return len(p), nil
}
