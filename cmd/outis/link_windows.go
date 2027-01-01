// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"net"

	"golang.org/x/sys/windows"
)

// listenPrivately relies on the data folder's permissions, which the socket
// file takes over: in a user's own folder other users have none.
func listenPrivately(path string) (*net.UnixListener, error) {
	return net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
}

func nobodyListens(err error) bool { return errors.Is(err, windows.WSAECONNREFUSED) }
