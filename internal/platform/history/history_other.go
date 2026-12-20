//go:build !linux && !darwin && !windows

package history

import (
	"errors"
	"os/exec"
)

var unsupported = errors.New("shared history unavailable on this platform")

func attach(Mapping) error                                 { return unsupported }
func verify(Mapping) bool                                  { return false }
func command(Mapping, string, []string) (*exec.Cmd, error) { return nil, unsupported }
