//go:build !unix

package cli

import (
	"errors"
	"os"
	"os/exec"
)

// execWith runs the command as a child where exec(2) is not available and
// passes on its exit code.
func execWith(cmd []string, env []string) error {
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Env = env
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return exitError{ee.ExitCode()}
	}
	return err
}
