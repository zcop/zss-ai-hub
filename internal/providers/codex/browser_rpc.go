//go:build linux || darwin

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// Keep only the fields used by sign-in. Provider error bodies are private.
type loginMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result *struct {
		AuthURL string `json:"authUrl"`
		LoginID string `json:"loginId"`
	} `json:"result"`
	Params struct {
		LoginID string `json:"loginId"`
		Success bool   `json:"success"`
	} `json:"params"`
}

type loginRPC struct {
	requests *json.Encoder
	replies  *os.File
	buffer   []byte
}

func (rpc *loginRPC) send(method string, id any, params any) error {
	err := rpc.requests.Encode(struct {
		ID     any    `json:"id,omitempty"`
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}{id, method, params})
	if err != nil {
		return errors.New("Codex closed its sign-in session")
	}
	return nil
}

func (rpc *loginRPC) request(ctx context.Context, method string, id int, params any) (loginMessage, error) {
	if err := rpc.send(method, id, params); err != nil {
		return loginMessage{}, err
	}
	for {
		reply, _, err := rpc.next(ctx, nil)
		if err != nil {
			return loginMessage{}, err
		}
		if string(reply.ID) != strconv.Itoa(id) || reply.Method != "" {
			continue
		}
		if reply.Result == nil {
			return loginMessage{}, errors.New("could not start browser sign-in, check Codex or try --device-auth")
		}
		return reply, nil
	}
}

func (rpc *loginRPC) start(ctx context.Context) (loginMessage, error) {
	client := map[string]any{"clientInfo": map[string]string{"name": "zai", "version": "1"}}
	if _, err := rpc.request(ctx, "initialize", 0, client); err != nil {
		return loginMessage{}, err
	}
	if err := rpc.send("initialized", nil, nil); err != nil {
		return loginMessage{}, err
	}
	return rpc.request(ctx, "account/login/start", 1, map[string]string{"type": "chatgpt"})
}

// Poll the private terminal alongside Codex so a normal browser callback
// completes immediately and no reader remains blocked on stdin after login.
func (rpc *loginRPC) next(ctx context.Context, terminal *os.File) (msg loginMessage, pasteReady bool, err error) {
	fds := []unix.PollFd{{Fd: int32(rpc.replies.Fd()), Events: unix.POLLIN}}
	if terminal != nil {
		fds = append(fds, unix.PollFd{Fd: int32(terminal.Fd()), Events: unix.POLLIN})
	}
	for {
		if err := ctx.Err(); err != nil {
			return msg, false, err
		}
		if line, rest, ok := bytes.Cut(rpc.buffer, []byte{'\n'}); ok {
			rpc.buffer = rest
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			if err := json.Unmarshal(line, &msg); err != nil {
				return msg, false, errors.New("invalid Codex sign-in response")
			}
			return msg, false, nil
		}
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR || (n == 0 && err == nil) {
			continue
		}
		if err != nil {
			return msg, false, errors.New("could not wait for Codex sign-in")
		}
		if fds[0].Revents == 0 {
			return msg, true, nil
		}
		var chunk [8192]byte
		count, err := rpc.replies.Read(chunk[:])
		if err != nil {
			return msg, false, errors.New("Codex closed its sign-in session")
		}
		rpc.buffer = append(rpc.buffer, chunk[:count]...)
		if len(rpc.buffer) > 1<<20 {
			return msg, false, errors.New("oversized Codex sign-in response")
		}
	}
}
