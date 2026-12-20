//go:build linux || darwin

package codex

import (
	"context"
	"errors"
)

var (
	errProfileChanged = errors.New("Codex login or daemon changed during the check, retry")
	errRefreshFailed  = errors.New("Codex could not refresh the selected ChatGPT session")
)

// RefreshSession asks the selected home's Codex process to perform its own
// token rotation. Never hold auth.lock during this RPC: Codex needs that lock
// to commit. The manager rechecks the resulting document even on RPC failure.
func (a Adapter) RefreshSession(ctx context.Context, home string, expected []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(expected) == 0 || len(expected) > 1<<20 {
		return errProfileChanged
	}
	login, err := renewalLogin(expected)
	if err != nil || !login.hasAccessAndRefresh() || login.user == "" || login.workspace == "" {
		return errors.New("refresh requires a renewable ChatGPT login with a known user and workspace")
	}
	return a.withProfileRPC(ctx, home, expected, "chatgpt", login.workspace, errRefreshFailed, func(rpc *daemonRPC) error {
		return rpc.refreshChatGPT(login.user, login.workspace)
	})
}

func (rpc *daemonRPC) refreshChatGPT(user, workspace string) error {
	var result struct {
		Account          struct{ Type string }
		UserID           string
		WorkspaceRouting struct{ ChatGPTAccountID string }
	}
	if err := rpc.call("account/read", map[string]bool{"refreshToken": true}, &result); err != nil {
		return errRefreshFailed
	}
	// Identity fields are optional on older app servers. The manager always
	// checks user and workspace against the newly read file before retrying.
	if result.Account.Type != "chatgpt" || (result.UserID != "" && result.UserID != user) ||
		(result.WorkspaceRouting.ChatGPTAccountID != "" && result.WorkspaceRouting.ChatGPTAccountID != workspace) {
		return errRefreshFailed
	}
	return nil
}
