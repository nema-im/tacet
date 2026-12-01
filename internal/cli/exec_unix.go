//go:build unix

package cli

import (
	"fmt"
	"os/exec"
	"syscall"
)

// execWith replaces tacet with the command, so signals and the exit code
// belong to the command and no tacet process keeps the values in memory.
func execWith(cmd []string, env []string) error {
	path, err := exec.LookPath(cmd[0])
	if err != nil {
		return err
	}
	if err := syscall.Exec(path, cmd, env); err != nil {
		return fmt.Errorf("%s: %w", cmd[0], err)
	}
	return nil
}
