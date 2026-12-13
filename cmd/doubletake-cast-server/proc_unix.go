//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// setProcessGroup detaches a cast from the server's process group so stopping
// the service (or a terminal Ctrl-C) does not kill a cast that is already
// playing.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
