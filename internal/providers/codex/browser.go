//go:build linux || darwin

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"zss.local/zai/internal/manager/provider"
)

// browserLogin handles interactive POSIX sessions. For non-terminal stdin,
// leave the native Codex CLI in charge of its normal sign-in behavior.
func browserLogin(ctx context.Context, home string, terminal provider.Terminal, proxyURL string) (handled bool, err error) {
	input, ok := terminal.In.(*os.File)
	if !ok {
		return false, nil
	}
	fd := int(input.Fd())
	original, err := unix.IoctlGetTermios(fd, getTerminal)
	if errors.Is(err, unix.ENOTTY) {
		return false, nil
	}
	if err != nil {
		return true, errors.New("cannot inspect sign-in terminal")
	}

	// Never write a sign-in URL to redirected stderr or the CLI output stream.
	prompt, ok := terminal.Err.(*os.File)
	if !ok || !isTerminal(prompt) {
		prompt, err = os.OpenFile("/dev/tty", os.O_WRONLY, 0)
		if err != nil {
			return true, errors.New("browser sign-in requires an interactive terminal, try --device-auth")
		}
		defer prompt.Close()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	private := *original
	private.Lflag &^= unix.ECHO | unix.ECHONL
	private.Lflag |= unix.ICANON
	if unix.IoctlSetTermios(fd, setTerminal, &private) != nil {
		return true, errors.New("cannot hide pasted sign-in input")
	}
	defer func() {
		if unix.IoctlSetTermios(fd, setTerminal, original) != nil {
			err = errors.Join(err, errors.New("could not restore terminal settings"))
		}
	}()
	err = runBrowserLogin(ctx, home, input, prompt, proxyURL)
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("browser sign-in timed out, start a new sign-in")
	}
	return true, err
}

func isTerminal(file *os.File) bool {
	_, err := unix.IoctlGetTermios(int(file.Fd()), getTerminal)
	return err == nil
}

func runBrowserLogin(ctx context.Context, home string, input *os.File, prompt io.Writer, proxyURL string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd, err := command(ctx, "app-server", "--listen", "stdio://")
	if err != nil {
		return err
	}
	cmd.Dir = home
	cmd.Env = profileEnvironmentForRoute(home, proxyURL)
	return withAppServer(cmd, func(stdin io.Writer, replies *os.File) error {
		rpc := loginRPC{requests: json.NewEncoder(stdin), replies: replies}
		return waitForLogin(ctx, &rpc, input, prompt, proxyURL != "")
	})
}

// withAppServer runs a bounded stdio exchange. Callers must watch the
// command context while reading replies so the entire process group can be
// cleaned up together on cancellation.
func withAppServer(cmd *exec.Cmd, exchange func(io.Writer, *os.File) error) error {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	replies, output, err := os.Pipe()
	if err != nil {
		return err
	}
	defer replies.Close()
	cmd.Stdout = output
	// Codex may be a Node wrapper around a native child. The RPC poll loop
	// handles cancellation, so keep both processes in our own group until
	// shutdown instead of letting CommandContext kill just the wrapper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = nil
	err = cmd.Start()
	output.Close()
	if err != nil {
		return errors.New("could not start Codex app-server")
	}
	defer func() {
		// EOF gives the server a chance to close its callback listener. Wait
		// briefly for pipe hangup, then clean up any remaining descendants
		// before reaping the group leader and releasing its process ID.
		stdin.Close()
		unix.Poll([]unix.PollFd{{Fd: int32(replies.Fd())}}, 500)
		unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
		cmd.Wait()
	}()

	return exchange(stdin, replies)
}

func waitForLogin(ctx context.Context, rpc *loginRPC, input *os.File, prompt io.Writer, proxied bool) error {
	startup, endStartup := context.WithTimeout(ctx, 15*time.Second)
	reply, err := rpc.start(startup)
	endStartup()
	if err != nil {
		return err
	}
	if reply.Result.LoginID == "" {
		return errors.New("Codex did not start a ChatGPT sign-in session")
	}
	callback, err := parseBrowserCallback(reply.Result.AuthURL)
	if err != nil {
		return err
	}
	instruction := "Open this URL in your browser"
	if proxied {
		// The system browser may be an already-running process with a
		// different route. Keep the URL on the private terminal.
		instruction = "Open this URL in a browser configured for the profile's proxy. ZAI only sets the proxy for Codex."
	}
	if _, err := fmt.Fprintf(prompt, "%s\n%s\nWaiting for the browser. Over SSH, paste the full callback URL and press Enter. Pasted input is hidden.\n", instruction, reply.Result.AuthURL); err != nil {
		return errors.New("cannot display sign-in prompt")
	}
	if !proxied {
		openBrowser(ctx, reply.Result.AuthURL)
	}
	for {
		message, pasteReady, err := rpc.next(ctx, input)
		if err != nil {
			return err
		}
		if pasteReady {
			var buf [maxLoginURL + 1]byte
			n, err := input.Read(buf[:])
			if err != nil || n == 0 {
				return errors.New("browser sign-in canceled")
			}
			target, valid := callback.target(strings.TrimSpace(string(buf[:n])))
			if !valid {
				fmt.Fprintln(prompt, "Paste the complete callback URL from this sign-in attempt.")
				continue
			}
			if err := deliverCallback(ctx, target); err != nil {
				return err
			}
			input = nil
		} else if message.Method == "account/login/completed" && message.Params.LoginID == reply.Result.LoginID {
			if !message.Params.Success {
				return errors.New("Codex did not complete browser sign-in, start a new sign-in")
			}
			return nil
		}
	}
}

func openBrowser(ctx context.Context, authURL string) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CLIENT") != "" {
		return
	}
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	} else if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return
	}
	// The printed URL remains usable if no desktop opener is installed.
	cmd := exec.CommandContext(ctx, opener, authURL)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
