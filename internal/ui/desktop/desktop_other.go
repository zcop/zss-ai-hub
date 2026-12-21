//go:build !windows && (!cgo || (!linux && !darwin))

package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// This fallback is used on unsupported desktop targets and Linux or macOS
// builds made with CGO disabled. Native CGO builds use the platform Gio UI.
func runDesktop(ctx context.Context, cli string) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errors.New("could not open a local desktop connection")
	}
	defer listener.Close()
	dir, err := os.MkdirTemp("", "zai-window-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "index.html")
	b := &bridge{
		host: listener.Addr().String(), bootstrap: rand.Text() + rand.Text(), last: time.Now(),
		claimed: func() { _ = os.Remove(path) },
		run:     func(ctx context.Context, args []string) ([]byte, error) { return command(ctx, cli, args) },
	}
	page := fmt.Sprintf(`<!doctype html><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0; url=http://%s/#%s"><title>Z AI Hub</title>`, b.host, b.bootstrap)
	if err = os.WriteFile(path, []byte(page), 0600); err != nil {
		return err
	}
	server := &http.Server{Handler: b, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 110 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
	}()
	if err = openBrowserWindow(path); err != nil {
		return err
	}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			return err
		case now := <-tick.C:
			if b.expired(now) {
				return nil
			}
		}
	}
}

func openBrowserWindow(path string) error {
	file := filepath.ToSlash(path)
	uri := (&url.URL{Scheme: "file", Path: file}).String()
	var commands [][]string
	switch runtime.GOOS {
	case "darwin":
		for _, app := range []string{"Google Chrome", "Microsoft Edge", "Chromium"} {
			commands = append(commands, []string{"/Applications/" + app + ".app/Contents/MacOS/" + app, "--app=" + uri})
		}
		commands = append(commands, []string{"/usr/bin/open", path})
	default:
		for _, app := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			commands = append(commands, []string{app, "--app=" + uri})
		}
		commands = append(commands, []string{"xdg-open", uri})
	}
	for _, args := range commands {
		cmd := exec.Command(args[0], args[1:]...)
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return errors.New("could not open a browser window for Z AI Hub")
}

func configureCommand(*exec.Cmd) {}
