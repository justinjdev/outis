// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

//go:build !windows

package main

import (
	"errors"
	"net"
	"syscall"
)

// listenPrivately makes the socket file readable by this user only from the
// moment it exists. The mask is the whole process's, but it only ever makes
// another new file more private, and this runs while Outis starts.
func listenPrivately(path string) (*net.UnixListener, error) {
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	return net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
}

func nobodyListens(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
