// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package smtptest

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
)

// Held stands in front of a relay and keeps each connection waiting until
// Release, so a test can act while a letter is on its way.
type Held struct {
	Port        int
	Connections atomic.Int32
	Release     func() // may be called more than once
}

func (r *Relay) Hold(t testing.TB) *Held {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	let := make(chan struct{})
	h := &Held{Port: ln.Addr().(*net.TCPAddr).Port, Release: sync.OnceFunc(func() { close(let) })}
	t.Cleanup(func() {
		_ = ln.Close()
		h.Release()
	})
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			h.Connections.Add(1)
			go func() {
				defer func() { _ = in.Close() }()
				<-let
				out, err := net.DialTCP("tcp", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: r.Port})
				if err != nil {
					return
				}
				defer func() { _ = out.Close() }()
				go func() { _, _ = io.Copy(out, in) }()
				_, _ = io.Copy(in, out)
			}()
		}
	}()
	return h
}
