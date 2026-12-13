//go:build !unix

package main

import "os/exec"

// setProcessGroup is a no-op where POSIX process groups are unavailable.
func setProcessGroup(cmd *exec.Cmd) {}
