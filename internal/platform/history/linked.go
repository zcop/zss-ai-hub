//go:build darwin || windows

package history

import "os/exec"

func command(_ Mapping, binary string, args []string) (*exec.Cmd, error) {
	return exec.Command(binary, args...), nil
}
