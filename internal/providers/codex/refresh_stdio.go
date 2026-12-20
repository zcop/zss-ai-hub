//go:build linux || darwin

package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// Use the daemon for this exact home if one is running. Otherwise use a
// bounded stdio exchange with the selected home and no ambient credentials.
func (a Adapter) withProfileRPC(ctx context.Context, home string, expected []byte, mode, workspace string, failure error, call func(*daemonRPC) error) error {
	return a.withProfileRPCOptions(ctx, home, expected, mode, workspace, failure, false, call)
}

func (a Adapter) withProfileRPCOptions(ctx context.Context, home string, expected []byte, mode, workspace string, failure error, experimental bool, call func(*daemonRPC) error) error {
	if err := a.verifyRPCTarget(home, expected, mode, workspace); err != nil {
		return err
	}
	path, socket, err := daemonSocket(home)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	run := func(rpc *daemonRPC) error {
		if err := rpc.initializeWithCapabilities(home, experimental); err != nil {
			return failure
		}
		// Initialization may itself have triggered a rotation or a daemon
		// may have started in the meantime. Do not refresh a second time.
		if err := a.verifyRPCTarget(home, expected, mode, workspace); err != nil {
			return err
		}
		_, current, err := daemonSocket(home)
		if err != nil || (current == nil) != (socket == nil) || (socket != nil && !os.SameFile(current, socket)) {
			return errProfileChanged
		}
		return call(rpc)
	}
	if socket != nil {
		// Never launch a second server when an existing one cannot answer.
		err = withDaemonRPC(ctx, path, run)
	} else {
		_, store, storageErr := liveStorageConfig(home)
		if storageErr != nil {
			return storageErr
		}
		if store == nil {
			err = withStdioRPC(ctx, home, run)
		} else {
			cmd, cmdErr := isolatedCommand(ctx, home, "app-server", "--listen", "stdio://")
			if cmdErr != nil {
				return cmdErr
			}
			for _, name := range []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "DISPLAY", "WAYLAND_DISPLAY"} {
				if value, ok := os.LookupEnv(name); ok {
					cmd.Env = append(cmd.Env, name+"="+value)
				}
			}
			err = withStdioRPCCommand(ctx, cmd, run)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !errors.Is(err, errProfileChanged) {
		return failure
	}
	return err
}

func (a Adapter) verifyRPCTarget(home string, expected []byte, mode, workspace string) error {
	dir, err := os.Lstat(home)
	if err != nil || !filepath.IsAbs(home) || !dir.IsDir() {
		return errProfileChanged
	}
	config, store, err := liveStorageConfig(home)
	if err != nil {
		return err
	}
	if a.legacyProxyURL != "" && config["chatgpt_base_url"] == a.legacyProxyURL {
		// The worker knows the exact capability URL it owns. Keep other
		// endpoint restrictions, including selected profile overrides.
		delete(config, "chatgpt_base_url")
	}
	if !safeProfileConfig(config, mode, workspace) {
		return errors.New("cannot safely use this Codex provider, login or workspace configuration")
	}
	if store != nil {
		current, err := store.Read()
		if err != nil || !bytes.Equal(current, expected) {
			return errProfileChanged
		}
		return nil
	}
	f, err := os.OpenFile(a.CredentialPath(home), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return errProfileChanged
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !ownedByUser(st) || st.Size() != int64(len(expected)) {
		return errProfileChanged
	}
	current, err := io.ReadAll(io.LimitReader(f, int64(len(expected))+1))
	if err != nil || !bytes.Equal(current, expected) {
		return errProfileChanged
	}
	return nil
}

func withStdioRPC(ctx context.Context, home string, call func(*daemonRPC) error) error {
	cmd, err := isolatedCommand(ctx, home, "app-server", "--listen", "stdio://")
	if err != nil {
		return err
	}
	return withStdioRPCCommand(ctx, cmd, call)
}

func withStdioRPCCommand(ctx context.Context, cmd *exec.Cmd, call func(*daemonRPC) error) error {
	return withAppServer(cmd, func(stdin io.Writer, replies *os.File) error {
		deadline, ok := ctx.Deadline()
		if !ok || replies.SetReadDeadline(deadline) != nil {
			return errDaemonUnknown
		}
		stop := context.AfterFunc(ctx, func() { replies.SetReadDeadline(time.Now()) })
		defer stop()
		scanner := bufio.NewScanner(io.LimitReader(replies, 16<<20))
		scanner.Buffer(nil, 1<<20)
		conn := &stdioRPC{ctx, json.NewEncoder(stdin), scanner}
		return call(&daemonRPC{conn: conn})
	})
}

type stdioRPC struct {
	ctx      context.Context
	requests *json.Encoder
	replies  *bufio.Scanner
}

func (s *stdioRPC) WriteJSON(value any) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return s.requests.Encode(value)
}

func (s *stdioRPC) ReadJSON(value any) error {
	if s.ctx.Err() != nil || !s.replies.Scan() {
		return errDaemonUnknown
	}
	return json.Unmarshal(s.replies.Bytes(), value)
}
