//go:build linux || darwin

package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const parentMarker = "ZAI_RELAY_PARENT"

func lockStartup(ctx context.Context, root string) (*os.File, error) {
	dir, err := privateDir(root, true)
	if err != nil {
		return nil, err
	}
	// Serialize the parent-side handshake. A simultaneous start should
	// observe a ready control socket, never an intermediate worker lease.
	starter, err := os.Open(dir)
	if err != nil {
		return nil, errControl
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := unix.Flock(int(starter.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return starter, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			starter.Close()
			return nil, errControl
		}
		select {
		case <-ctx.Done():
			starter.Close()
			return nil, ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func Start(ctx context.Context, root, home string) (State, error) {
	return startWorker(ctx, root, home, false)
}

func StartProxy(ctx context.Context, root, home string) (State, error) {
	return startWorker(ctx, root, home, true)
}

func startWorker(ctx context.Context, root, home string, proxy bool) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(home) {
		return State{}, errControl
	}
	starter, err := lockStartup(ctx, root)
	if err != nil {
		return State{}, err
	}
	defer starter.Close()
	r, _, err := request(ctx, root, inspect)
	current := r.State
	if err == nil && current.Temporary {
		return current, errTemporary
	}
	if err == nil && current.Status != "stopped" && current.Proxy != proxy {
		if current.Proxy {
			return current, ErrProxyRunning
		}
		return current, ErrRelayRunning
	}
	if err != nil || current.Status != "stopped" {
		return current, err
	}
	binary, err := os.Executable()
	if err != nil {
		return State{}, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return State{}, err
	}
	defer reader.Close()
	cmd := exec.Command(binary, ChildCommand)
	if proxy {
		if _, err := proxyToken(root, true); err != nil {
			writer.Close()
			return State{}, err
		}
		cmd.Args = append(cmd.Args, "--proxy")
	}
	cmd.Dir = root
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		switch strings.ToUpper(name) {
		case "PATH", "HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "LANG", "LC_ALL", "DBUS_SESSION_BUS_ADDRESS",
			"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "ZAI_TEST_RELAY_ROOT", "ZAI_TEST_RELAY":
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "ZAI_HOME="+root, "CODEX_HOME="+home, parentMarker+"="+strconv.Itoa(os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{writer}
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return State{}, errors.New("cannot start the relay process")
	}
	go cmd.Wait()
	if reader.SetReadDeadline(time.Now().Add(10*time.Second)) != nil {
		return State{}, errControl
	}
	stop := context.AfterFunc(ctx, func() { reader.Close() })
	defer stop()
	var ready [1]byte
	if _, err := io.ReadFull(reader, ready[:]); err != nil || ready[0] != 1 {
		if err := ctx.Err(); err != nil {
			return State{}, err
		}
		return State{}, errors.New("relay did not start, check catalog, loopback access and ZAI_HOME path permissions and length")
	}
	return Status(root)
}

func Run(ctx context.Context, m Service, provider Provider) error {
	return runWorker(ctx, m, provider, false)
}

func RunProxy(ctx context.Context, m Service, provider Provider) error {
	return runWorker(ctx, m, provider, true)
}

// ServeProxyForeground owns the same service lease as a detached proxy.
func ServeProxyForeground(ctx context.Context, m Service, provider Provider) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	transport := upstream()
	defer transport.CloseIdleConnections()
	starter, err := lockStartup(ctx, m.Root())
	if err != nil {
		return err
	}
	unlock := sync.OnceValue(starter.Close)
	defer unlock()
	token, err := proxyToken(m.Root(), true)
	if err != nil {
		return err
	}
	return serveWorker(ctx, m, provider, transport, unlock, nil, token)
}

// WithProxyControl serializes link changes with detached/foreground startup.
func WithProxyControl(ctx context.Context, root string, operation func() error) error {
	starter, err := lockStartup(ctx, root)
	if err != nil {
		return err
	}
	defer starter.Close()
	return operation()
}

func PrepareProxy(ctx context.Context, root string) (string, error) {
	var endpoint string
	err := WithProxyControl(ctx, root, func() error {
		token, err := proxyToken(root, true)
		if err == nil {
			endpoint = "http://" + proxyAddress + "/" + token + "/backend-api"
		}
		return err
	})
	return endpoint, err
}

func runWorker(ctx context.Context, m Service, provider Provider, proxy bool) error {
	const fd = 3
	var st unix.Stat_t
	flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if os.Getenv(parentMarker) != strconv.Itoa(os.Getppid()) || err != nil || flags&unix.O_ACCMODE != unix.O_WRONLY ||
		unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return errors.New("use zai start relay to launch the relay")
	}
	unix.CloseOnExec(fd)
	os.Unsetenv(parentMarker)
	ready := os.NewFile(fd, "relay-ready")
	defer ready.Close()
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	transport := upstream()
	defer transport.CloseIdleConnections()
	if proxy {
		token, err := proxyToken(m.Root(), false)
		if err != nil {
			return err
		}
		return serveWorker(ctx, m, provider, transport, func() error {
			_, err := ready.Write([]byte{1})
			return err
		}, nil, token)
	}
	return serve(ctx, m, provider, transport, ready)
}

// Launch keeps the control connection alive for exactly the attached client
// lifetime. The service revokes this launch's token when the connection ends.
func Launch(ctx context.Context, root string, launch LaunchFunc) error {
	result, c, err := request(ctx, root, attach)
	if err != nil {
		return err
	}
	if c == nil {
		return ErrStopped
	}
	defer c.Close()
	err = launch(ctx, result.Address, certPath(root), result.Token)
	// The server closes its half after revoking the token. This lets the
	// caller stop the service immediately after the last window exits.
	if conn, ok := c.(*net.UnixConn); ok && conn.CloseWrite() == nil && conn.SetReadDeadline(time.Now().Add(time.Second)) == nil {
		var b [1]byte
		_, _ = conn.Read(b[:])
	}
	return err
}
