// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

//go:build !windows

package web

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestStartLeavesNoFinishedProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // our own test binary
	start(cmd)
	if cmd.Process == nil {
		t.Fatal("it did not start")
	}
	pid := cmd.Process.Pid
	for deadline := time.Now().Add(10 * time.Second); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it is still listed")
		}
	}
	start(exec.Command("/made/up/program")) // must not wait for what never ran
}
