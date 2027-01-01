// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

//go:build !windows

package schedule

import (
	"os/exec"
	"syscall"
)

// Detach lets cmd outlive the program that starts it: in a session of its own
// it gets none of the signals that end that program's group or terminal.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
