// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/justinjdev/outis/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// How `outis mcp`, which the assistant starts, reaches the running Outis: over
// a socket file in the data folder that only this user can open. The side that
// connects sends one line, linkHello; Outis answers with its own, and from then
// on the lines are MCP's. Each connection is a chat with a batch of its own.

const (
	linkFile    = "claude.sock"
	linkVersion = 1
	linkStall   = 30 * time.Second
	maxHello    = 4096
)

// linkWait is how long either side waits for the first line; shorter in tests.
var linkWait = 5 * time.Second

type linkHello struct {
	Outis    int    `json:"outis"` // linkVersion
	Profile  string `json:"profile,omitempty"`
	Headless bool   `json:"headless,omitempty"`
}

func linkPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), linkFile)
}

var errLinkTaken = errors.New("another Outis that runs on this data folder already answers it")

// listenLink makes the socket file. One left by an Outis that ended is
// replaced; anything else in its place is left alone.
func listenLink(path string) (*net.UnixListener, error) {
	switch st, err := os.Lstat(path); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	case st.Mode().Type() != os.ModeSocket:
		return nil, fmt.Errorf("%s is in the way", path)
	default:
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			_ = conn.Close()
			return nil, errLinkTaken
		}
		if !nobodyListens(err) {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := listenPrivately(path)
	if errors.Is(err, syscall.EINVAL) {
		return nil, fmt.Errorf("the path %s is too long or can't hold a socket", path)
	}
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(false) // by then it may be another Outis's
	return ln, nil
}

// link serves the assistants connected to this Outis.
type link struct {
	path string
	file os.FileInfo
	ln   net.Listener
	opts mcpserver.Options

	ctx   context.Context
	stop  context.CancelFunc
	conns sync.WaitGroup
}

// startLink listens beside opts.ConfigPath. opts are those of every connection;
// its profile and headless come from the connection itself.
func startLink(opts mcpserver.Options) (*link, error) {
	path := linkPath(opts.ConfigPath)
	ln, err := listenLink(path)
	if err != nil {
		return nil, err
	}
	l := &link{path: path, ln: ln, opts: opts}
	l.file, _ = os.Lstat(path)
	l.ctx, l.stop = context.WithCancel(context.Background())
	l.conns.Go(l.accept)
	return l, nil
}

func (l *link) accept() {
	for {
		conn, err := l.ln.Accept()
		if l.ctx.Err() != nil {
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		if err != nil { // such as too many open files
			log.Printf("Warning: an assistant could not connect: %v", err)
			select {
			case <-l.ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		l.conns.Go(func() { l.serve(conn) })
	}
}

func (l *link) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	quit := context.AfterFunc(l.ctx, func() { _ = conn.Close() })
	defer quit()
	in := bufio.NewReaderSize(conn, maxHello)
	_ = conn.SetDeadline(time.Now().Add(linkWait))
	hello, err := readHello(in)
	if err != nil {
		if !errors.Is(err, io.EOF) { // another Outis only looking whether one answers
			log.Printf("Warning: refused a connection to %s: %v", linkFile, err)
		}
		return
	}
	opts := l.opts
	opts.ProfileID, opts.Headless = hello.Profile, hello.Headless
	s, err := mcpserver.New(opts)
	if err != nil {
		log.Printf("Warning: an assistant could not connect: %v", err)
		return
	}
	defer func() { _ = s.Close() }()
	// before the SDK waits for the call in hand, which this cuts short
	defer context.AfterFunc(l.ctx, func() { _ = s.Close() })()
	if err := writeHello(conn, linkHello{Outis: linkVersion}); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	_ = s.MCP.Run(l.ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: stallGuard{conn}}) // ends when either side closes
}

// problem says why no assistant can connect any more, nil when one can.
func (l *link) problem() error {
	if l.ctx.Err() != nil {
		return errors.New("Outis is closing")
	}
	if now, err := os.Lstat(l.path); err != nil || !os.SameFile(now, l.file) {
		return fmt.Errorf("its file %s was removed or replaced. Restart Outis", l.path)
	}
	return nil
}

// close stops listening and ends the connections. Sends they started go on.
func (l *link) close() {
	l.stop()
	_ = l.ln.Close()
	if now, err := os.Lstat(l.path); err == nil && os.SameFile(now, l.file) {
		_ = os.Remove(l.path)
	}
	l.conns.Wait()
}

// stallGuard gives up on a reader that takes nothing any more.
type stallGuard struct{ net.Conn }

func (c stallGuard) Write(b []byte) (int, error) {
	_ = c.SetWriteDeadline(time.Now().Add(linkStall))
	return c.Conn.Write(b)
}

func readHello(in *bufio.Reader) (h linkHello, err error) {
	line, err := in.ReadSlice('\n')
	if err != nil {
		if len(line) > 0 && errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return h, err
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &h); err != nil {
		return h, fmt.Errorf("its first line is not Outis's: %w", err)
	}
	if h.Outis != linkVersion {
		return h, fmt.Errorf("it speaks version %d, not %d; both must be the same Outis", h.Outis, linkVersion)
	}
	return h, nil
}

func writeHello(w io.Writer, h linkHello) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// dialLink connects to the Outis that runs on configPath's folder.
func dialLink(configPath string, hello linkHello) (io.ReadWriteCloser, error) {
	path := linkPath(configPath)
	if st, err := os.Lstat(path); err == nil && st.Mode().Type() != os.ModeSocket {
		return nil, fmt.Errorf("%s is not a socket", path)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, err
	}
	hello.Outis = linkVersion
	_ = conn.SetDeadline(time.Now().Add(linkWait))
	in := bufio.NewReader(conn)
	if err = writeHello(conn, hello); err == nil {
		_, err = readHello(in)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return linkConn{stallGuard{conn}, in}, nil
}

// linkConn reads through the buffer that took the first line.
type linkConn struct {
	stallGuard
	in *bufio.Reader
}

func (c linkConn) Read(b []byte) (int, error) { return c.in.Read(b) }
