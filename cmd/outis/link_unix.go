// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

//go:build !windows

package main

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// listenPrivately makes the socket file readable by this user only from the
// moment it exists. The mask is the whole process's, but it only makes another
// new file or folder more private, and leaves its owner everything.
func listenPrivately(path string) (*net.UnixListener, error) {
	old := syscall.Umask(0o077)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

func nobodyListens(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
