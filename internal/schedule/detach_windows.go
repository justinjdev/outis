// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package schedule

import (
	"os/exec"
	"syscall"
)

const detachedProcess = 0x00000008 // DETACHED_PROCESS, not in package syscall

// Detach lets cmd outlive the program that starts it, without a console window.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP}
}
