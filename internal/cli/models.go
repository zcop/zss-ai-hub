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

func (c codexCommands) modelCommand(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	return modelCommand(ctx, c, args, out, asJSON)
}
func modelCommand(ctx context.Context, c providerCommands, args []string, out io.Writer, asJSON bool) error {
	var name string
	var refresh bool
	for _, arg := range args {
		switch {
		case arg == "--refresh" && !refresh:
			refresh = true
		case name == "" && arg != "" && !strings.HasPrefix(arg, "-"):
			name = arg
		default:
			if _, ok := c.(agyCommands); ok {
				return errors.New("usage: zai models agy [profile] [--refresh] [--json]")
			}
			return errors.New("usage: zai models codex [profile] [--refresh] [--json]")
		}
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	discover := m.Models
	if refresh {
		discover = m.RefreshModels
	}
	models, err := discover(ctx, name)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			Models []manager.Model `json:"models"`
		}{models})
	}
	for _, model := range models {
		marker := " "
		if model.IsDefault {
			marker = "*"
		}
		if _, err := fmt.Fprintf(out, "%s %s\t%s\n", marker, model.ID, model.Name); err != nil {
			return err
		}
	}
	return nil
}
