package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/worker"
	agyrelay "zss.local/zai/internal/relay/antigravity"
)

// agyNativeLaunch keeps the native AGY terminal as both the frontend and tool
// executor. ZAI supplies a short-lived loopback CloudCode proxy via
// CLOUD_CODE_URL so native tool calls, approvals, PATH, and model discovery
// stay untouched while requests authenticate with the active ZAI profile.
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
	listener, err := agyrelay.ListenCloudCodeProxy()
	if err != nil {
		return fmt.Errorf("cannot start the local Antigravity proxy: %w", err)
	}
	proxy := agyrelay.NewCloudCodeProxy(m)
	gatewayCtx, stopGateway := context.WithCancel(ctx)
	defer stopGateway()
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- agyrelay.ServeCloudCodeProxy(gatewayCtx, listener, proxy)
	}()

	cmd := exec.Command(real, args...)
	cmd.Stdin = terminal.In
	cmd.Stdout = terminal.Out
	cmd.Stderr = terminal.Err
	cmd.Env = cloudCodeEnvironment(os.Environ(), listener.Addr().String())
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

func cloudCodeEnvironment(base []string, address string) []string {
	// Strip inherited proxy/gateway overrides so nested launches never chain.
	filtered := make([]string, 0, len(base)+1)
	for _, item := range base {
		key := item
		if i := strings.IndexByte(item, '='); i >= 0 {
			key = item[:i]
		}
		if key == "CLOUD_CODE_URL" || key == "AGY_LLM_GATEWAY_URL" || key == "AGY_LLM_GATEWAY_API_KEY" {
			continue
		}
		filtered = append(filtered, item)
	}
	return append(filtered, "CLOUD_CODE_URL=http://"+address)
}
