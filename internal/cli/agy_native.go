package cli

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/worker"
	agyrelay "zss.local/zai/internal/relay/antigravity"
)

// agyNativeLaunch keeps the native AGY terminal as the frontend. ZAI only
// supplies a short-lived loopback Gemini gateway in the child environment.
// The worker side of that gateway uses private profile homes and never
// inherits these gateway variables.
func agyNativeLaunch(ctx context.Context, args []string, terminal manager.Terminal) error {
	if terminal.In == nil {
		return errors.New("native Antigravity launch needs an input terminal")
	}
	real, err := worker.NativeExecutable()
	if err != nil {
		return errors.New("cannot find the native agy executable on PATH")
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	m, err := manager.New(root, antigravity.Adapter{})
	if err != nil {
		return err
	}
	defer m.Close()
	workspace, err := os.Getwd()
	if err != nil {
		return err
	}
	listener, err := agyrelay.ListenGeminiGateway()
	if err != nil {
		return fmt.Errorf("cannot start the local Antigravity gateway: %w", err)
	}
	token, err := gatewayToken()
	if err != nil {
		_ = listener.Close()
		return err
	}
	backend := agyrelay.NewManagerGeminiBackend(m, workspace)
	defer backend.Close()
	gatewayCtx, stopGateway := context.WithCancel(ctx)
	defer stopGateway()
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- agyrelay.ServeGeminiGateway(gatewayCtx, listener, backend, token)
	}()

	cmd := exec.Command(real, args...)
	cmd.Stdin = terminal.In
	cmd.Stdout = terminal.Out
	cmd.Stderr = terminal.Err
	cmd.Env = gatewayEnvironment(os.Environ(), listener.Addr().String(), token)
	processDone := make(chan error, 1)
	go func() { processDone <- cmd.Run() }()

	var processErr error
	select {
	case processErr = <-processDone:
		stopGateway()
	case gatewayErr := <-serverDone:
		if gatewayErr != nil {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			processErr = <-processDone
			return gatewayErr
		}
		processErr = <-processDone
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		processErr = <-processDone
	}
	// ServeGeminiGateway closes the listener during shutdown. If the native
	// process returned first, wait for its goroutine before releasing manager
	// state and profile workers.
	if gatewayCtx.Err() == nil {
		stopGateway()
	}
	select {
	case <-serverDone:
	case <-ctx.Done():
		<-serverDone
	}
	return processErr
}

func gatewayToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(cryptorand.Reader, raw); err != nil {
		return "", errors.New("cannot create an Antigravity gateway token")
	}
	return hex.EncodeToString(raw), nil
}

func gatewayEnvironment(base []string, address, token string) []string {
	// Strip inherited gateway values first. This avoids nesting a stale relay
	// when a user starts AGY from another ZAI-managed terminal.
	filtered := make([]string, 0, len(base)+2)
	for _, item := range base {
		key := item
		if i := strings.IndexByte(item, '='); i >= 0 {
			key = item[:i]
		}
		if key == "AGY_LLM_GATEWAY_URL" || key == "AGY_LLM_GATEWAY_API_KEY" {
			continue
		}
		filtered = append(filtered, item)
	}
	return append(filtered,
		"AGY_LLM_GATEWAY_URL=http://"+address,
		"AGY_LLM_GATEWAY_API_KEY="+token,
	)
}
