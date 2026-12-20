package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"zss.local/zai/internal/manager"
)

func (c codexCommands) workingHomeCommand(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	usage := errors.New("usage: zai switch codex --home [path|default] [--json]")
	if len(args) > 1 || len(args) == 1 && (args[0] == "" || strings.HasPrefix(args[0], "-")) {
		return usage
	}
	var path string
	var err error
	if len(args) == 0 {
		root, err := managerRoot()
		if err != nil {
			return err
		}
		path, err = manager.ReadWorkingHome(root, c.adapter)
		if err != nil {
			return err
		}
	} else {
		m, err := c.openManager()
		if err != nil {
			return err
		}
		defer m.Close()
		path = args[0]
		if path == "default" {
			path = ""
		}
		path, err = m.SetWorkingHome(ctx, path)
		if err != nil {
			return err
		}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			Home string `json:"home"`
		}{path})
	}
	_, err = fmt.Fprintln(out, path)
	return err
}

func (c codexCommands) switchStatusCommand(ctx context.Context, flag string, out io.Writer, asJSON bool) error {
	root, err := managerRoot()
	if err != nil {
		return err
	}
	m, err := manager.PreviewCatalog(root, c.adapter)
	if err != nil {
		return err
	}
	defer m.Close()
	status, err := m.SwitchStatus(ctx)
	if err != nil {
		return err
	}
	if flag == "--active" {
		if asJSON {
			return json.NewEncoder(out).Encode(struct {
				Name string `json:"active,omitempty"`
				ID   string `json:"active_id,omitempty"`
			}{status.Active, status.ActiveID})
		}
		_, err = fmt.Fprintln(out, displayName(status.Active))
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			Switch manager.SwitchStatus `json:"switch"`
		}{status})
	}
	_, err = fmt.Fprintf(out, "Active %s\tWorking owner %s\tRecovery pending %t\tRestart required %t\n",
		displayName(status.Active), displayName(status.Owner), status.Pending, status.RestartRequired)
	return err
}

func (c codexCommands) captureWorkingCommand(ctx context.Context, out io.Writer, asJSON bool) error {
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	profile, err := m.CaptureWorkingLogin(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeAccount(out, profile)
	}
	_, err = fmt.Fprintf(out, "Saved the working login for %s\n", profile.Name)
	return err
}

func (c codexCommands) reapplyWorkingCommand(ctx context.Context, out io.Writer, asJSON, force bool) error {
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	profile, err := m.ReapplyActive(ctx, manager.SwitchOptions{RestartDaemon: force})
	if err != nil && profile.ID == "" {
		return err
	}
	if asJSON {
		return errors.Join(err, writeAccount(out, profile))
	}
	_, writeErr := fmt.Fprintf(out, "Applied the saved login for %s\n", profile.Name)
	return errors.Join(err, writeErr)
}
