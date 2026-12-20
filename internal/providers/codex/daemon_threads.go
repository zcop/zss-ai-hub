package codex

import (
	"context"
	"encoding/json"
	"net"

	"github.com/gorilla/websocket"
)

// The control socket carries app-server JSON-RPC over WebSocket. The URL
// supplies the HTTP Host header only. Never dial TCP or use an HTTP proxy.
func withDaemonRPC(ctx context.Context, path string, call func(*daemonRPC) error) error {
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}
	conn, _, err := dialer.DialContext(ctx, "ws://localhost/", nil)
	if err != nil {
		return errDaemonUnknown
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetReadLimit(16 << 20)
	return call(&daemonRPC{conn: conn})
}

type daemonRPC struct {
	conn interface {
		WriteJSON(any) error
		ReadJSON(any) error
	}
	id int
}

// Discard all provider details and notifications, including conversation
// metadata. Only the matching successful result can establish idle state.
func (d *daemonRPC) call(method string, params any, result any) error {
	d.id++
	err := d.conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": method, "id": d.id, "params": params})
	if err != nil {
		return errDaemonUnknown
	}
	for {
		var reply struct {
			ID     *int
			Result json.RawMessage
			Error  json.RawMessage
		}
		if err := d.conn.ReadJSON(&reply); err != nil {
			return errDaemonUnknown
		}
		if reply.ID == nil || *reply.ID != d.id {
			continue
		}
		if reply.Error != nil || json.Unmarshal(reply.Result, result) != nil {
			return errDaemonUnknown
		}
		return nil
	}
}

func (d *daemonRPC) initialize(home string) error {
	return d.initializeWithCapabilities(home, false)
}

func (d *daemonRPC) initializeWithCapabilities(home string, experimental bool) error {
	var init struct{ CodexHome string }
	params := map[string]any{"clientInfo": map[string]string{"name": "zai", "version": "0.0.1"}}
	if experimental {
		params["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	if d.call("initialize", params, &init) != nil || init.CodexHome != home {
		return errDaemonUnknown
	}
	if err := d.conn.WriteJSON(map[string]string{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return errDaemonUnknown
	}
	return nil
}

func (d *daemonRPC) checkThreads(home string) error {
	return d.walkThreads(home, func(thread daemonThread) error {
		if thread.Status.Type == "active" {
			// Includes a turn waiting for approval or user input.
			return errDaemonBusy
		}
		return nil
	})
}

func (d *daemonRPC) walkThreads(home string, visit func(daemonThread) error) error {
	if err := d.initialize(home); err != nil {
		return err
	}
	seen := make(map[string]bool)
	pageParams := map[string]string{}
	for {
		var page struct {
			Data       []string
			NextCursor *string
		}
		if d.call("thread/loaded/list", pageParams, &page) != nil || page.Data == nil {
			return errDaemonUnknown
		}
		for _, id := range page.Data {
			thread, err := d.readThread(id)
			if err != nil {
				return err
			}
			if err := visit(thread); err != nil {
				return err
			}
		}
		if page.NextCursor == nil {
			return nil
		}
		cursor := *page.NextCursor
		if cursor == "" || seen[cursor] {
			return errDaemonUnknown
		}
		seen[cursor] = true
		pageParams["cursor"] = cursor
	}
}

type daemonThread struct {
	ID     string
	Status struct {
		Type        string
		ActiveFlags json.RawMessage
	}
}

func (d *daemonRPC) readThread(id string) (daemonThread, error) {
	var detail struct{ Thread daemonThread }
	params := map[string]any{"threadId": id, "includeTurns": false}
	if id == "" || d.call("thread/read", params, &detail) != nil || detail.Thread.ID != id {
		return daemonThread{}, errDaemonUnknown
	}
	switch detail.Thread.Status.Type {
	case "idle", "notLoaded", "active":
		return detail.Thread, nil
	default:
		return daemonThread{}, errDaemonUnknown
	}
}
