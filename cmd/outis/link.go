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
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justinjdev/outis/internal/fsutil"
	"github.com/justinjdev/outis/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// How `outis mcp`, which the assistant starts, reaches the running Outis: over
// a socket file in the data folder that only this user can open. The side that
// connects sends one line, linkHello; Outis answers with its own, and from then
// on the lines are MCP's. Each connection is a chat with a batch of its own.

const (
	linkFile    = "claude.sock"
	linkLock    = "claude.lock" // held by the Outis that assistants reach
	linkVersion = 1
	linkStall   = 30 * time.Second
	maxHello    = 4096
	maxLinks    = 16
)

// linkWait is how long either side waits for the first line, and linkRetry how
// often an Outis tries to take over from another; both are shorter in tests.
var (
	linkWait  = 5 * time.Second
	linkRetry = 2 * time.Second
)

type linkHello struct {
	Outis    int    `json:"outis"` // linkVersion
	Profile  string `json:"profile,omitempty"`
	Headless bool   `json:"headless,omitempty"`
	Problem  string `json:"problem,omitempty"` // why Outis ends the connection, for the person
}

func linkPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), linkFile)
}

var (
	errLinkTaken    = errors.New("another Outis that runs on this data folder already answers it. This one takes over once that one closes")
	errLinkTooLong  = errors.New("is too long for a socket")
	errLinkInTheWay = errors.New("is in the way")
	errLinkVersion  = errors.New("both must be the same Outis")
	errLinkSilent   = errors.New("no answer")
)

// checkLinkPath refuses a path no socket address holds. The system's own error
// for it differs, and on Windows is not a clear one.
func checkLinkPath(path string) error {
	longest := 103 // macOS and the BSDs
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		longest = 107
	}
	if len(path) > longest {
		return fmt.Errorf("the path %s %w", path, errLinkTooLong)
	}
	return nil
}

// holdLinkLock takes the lock beside the socket. It tries for a moment, since an
// assistant looking whether Outis runs holds it for an instant too.
func holdLinkLock(socket string) (release func(), ok bool, err error) {
	for range 5 {
		release, ok, err = fsutil.TryLock(filepath.Join(filepath.Dir(socket), linkLock))
		if ok || err != nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	return release, ok, err
}

// outisRuns reports whether an Outis holds the lock. It makes no file.
func outisRuns(configPath string) bool {
	path := linkPath(configPath)
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), linkLock)); err != nil {
		return false
	}
	release, ok, err := holdLinkLock(path)
	if ok {
		release()
	}
	return !ok && err == nil
}

// listenLink makes the socket file. One left by an Outis that ended is
// replaced; anything else in its place is left alone. The caller holds the lock.
func listenLink(path string) (*net.UnixListener, error) {
	if err := checkLinkPath(path); err != nil {
		return nil, err
	}
	switch st, err := os.Lstat(path); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	case st.Mode().Type() != os.ModeSocket:
		return nil, fmt.Errorf("%s %w", path, errLinkInTheWay)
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
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(false) // by then it may be another Outis's
	return ln, nil
}

// link serves the assistants connected to this Outis.
type link struct {
	path string
	opts mcpserver.Options

	ctx   context.Context
	stop  context.CancelFunc
	conns sync.WaitGroup
	open  atomic.Int32

	mu      sync.Mutex
	ln      net.Listener // nil while err says why there is none
	file    os.FileInfo
	err     error
	release func() // the lock; kept without a listener, to show that Outis runs
}

// startLink listens beside opts.ConfigPath, or waits until the Outis that does
// has closed; problem says which. opts are those of every connection; its
// profile and headless come from the connection itself.
func startLink(opts mcpserver.Options) *link {
	l := &link{path: linkPath(opts.ConfigPath), opts: opts}
	l.ctx, l.stop = context.WithCancel(context.Background())
	if errors.Is(l.listen(), errLinkTaken) {
		l.conns.Go(l.takeOver)
	}
	return l
}

func (l *link) listen() error {
	release, ok, err := holdLinkLock(l.path)
	var ln net.Listener
	var file os.FileInfo
	switch {
	case err != nil:
	case !ok:
		err = errLinkTaken
	default:
		var made *net.UnixListener
		if made, err = listenLink(l.path); err == nil {
			ln = made
			file, _ = os.Lstat(l.path)
		}
		if errors.Is(err, errLinkTaken) {
			release()
			release = nil
		}
	}
	l.mu.Lock()
	l.ln, l.file, l.err, l.release = ln, file, err, release
	closed := l.ctx.Err()
	l.mu.Unlock()
	if closed != nil { // while this got the socket, so close may have found nothing to shut
		l.shut()
		return closed
	}
	if ln != nil {
		l.conns.Go(func() { l.accept(ln) })
	}
	return err
}

// takeOver tries again until the other Outis has closed.
func (l *link) takeOver() {
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(linkRetry):
		}
		switch err := l.listen(); {
		case l.ctx.Err() != nil:
		case errors.Is(err, errLinkTaken):
			continue
		case err != nil:
			log.Printf("Warning: AI assistants can't connect to this Outis: %v", err)
		default:
			log.Printf("AI assistants can connect to this Outis now.")
		}
		return
	}
}

func (l *link) accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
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
		if errors.Is(err, errLinkVersion) { // so that the other side can say so
			_ = writeHello(conn, linkHello{Outis: linkVersion})
		}
		if !errors.Is(err, io.EOF) { // another Outis only looking whether one answers
			log.Printf("Warning: refused a connection to %s: %v", linkFile, err)
		}
		return
	}
	defer l.open.Add(-1)
	if l.open.Add(1) > maxLinks {
		_ = writeHello(conn, linkHello{Outis: linkVersion, Problem: fmt.Sprintf("Outis already has %d chats connected. Close one of them, then ask again.", maxLinks)})
		return
	}
	opts := l.opts
	opts.ProfileID, opts.Headless = hello.Profile, hello.Headless
	s, err := mcpserver.New(opts)
	if err != nil {
		log.Printf("Warning: an assistant could not connect: %v", err)
		_ = writeHello(conn, linkHello{Outis: linkVersion, Problem: "Outis runs, but could not set up this chat. Its log says why."})
		return
	}
	defer func() { _ = s.Close() }()
	// before the SDK waits for the call in hand, which this cuts short
	defer context.AfterFunc(l.ctx, func() { _ = s.Close() })()
	if err := writeHello(conn, linkHello{Outis: linkVersion}); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	_ = s.MCP.Run(l.ctx, paced{&mcp.IOTransport{Reader: io.NopCloser(in), Writer: stallGuard{conn}}}) // ends when either side closes
}

// problem says why no assistant can connect now, nil when one can.
func (l *link) problem() error {
	if l.ctx.Err() != nil {
		return errors.New("this Outis is closing")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	if now, err := os.Lstat(l.path); err != nil || !os.SameFile(now, l.file) {
		return fmt.Errorf("its file %s was removed or replaced. Restart Outis", l.path)
	}
	return nil
}

// close stops listening and ends the connections. Sends they started go on.
func (l *link) close() {
	l.stop()
	l.shut()
	l.conns.Wait()
	l.shut() // what takeOver got just before
}

func (l *link) shut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln != nil {
		_ = l.ln.Close()
		if now, err := os.Lstat(l.path); err == nil && os.SameFile(now, l.file) {
			_ = os.Remove(l.path)
		}
		l.ln = nil
	}
	if l.release != nil {
		l.release()
		l.release = nil
	}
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
		return h, fmt.Errorf("it speaks version %d, not %d; %w", h.Outis, linkVersion, errLinkVersion)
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
	if err := checkLinkPath(path); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(path); err != nil {
		return nil, err
	} else if st.Mode().Type() != os.ModeSocket {
		return nil, fmt.Errorf("%s %w", path, errLinkInTheWay)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, err
	}
	hello.Outis = linkVersion
	_ = conn.SetDeadline(time.Now().Add(linkWait))
	in := bufio.NewReader(conn)
	var theirs linkHello
	if err = writeHello(conn, hello); err == nil {
		theirs, err = readHello(in)
	}
	switch {
	case errors.Is(err, errLinkVersion):
	case err != nil:
		err = fmt.Errorf("%w: %w", errLinkSilent, err)
	case theirs.Problem != "":
		err = refusal(theirs.Problem)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return linkConn{stallGuard{conn}, in}, nil
}

// refusal is what the running Outis says about a connection it ends.
type refusal string

func (r refusal) Error() string { return string(r) }

const notRunning = "Outis isn't running. Open the Outis app, or start its container, then ask again."

// whyUnreachable tells the person what dialLink's error means and what to do.
func whyUnreachable(configPath string, err error) string {
	var refused refusal
	switch {
	case errors.As(err, &refused):
		return string(refused)
	case errors.Is(err, errLinkTooLong):
		return "Outis can't be reached, because the path of its data folder is too long: " + linkPath(configPath)
	case errors.Is(err, errLinkVersion):
		return "The running Outis and the one Claude starts are different versions. Update both, then restart Outis and Claude."
	case errors.Is(err, errLinkSilent):
		return "Outis runs but doesn't answer. Restart Outis, then ask again."
	case errors.Is(err, errLinkInTheWay):
		return "Outis can't be reached, because another file is in the place of its connection: " + linkPath(configPath) + ". Move it away, restart Outis, then ask again."
	case errors.Is(err, os.ErrPermission):
		return "This user account may not connect to Outis at " + linkPath(configPath) + ". Run Claude and Outis as the same user, then ask again."
	case !errors.Is(err, os.ErrNotExist) && !nobodyListens(err):
		return fmt.Sprintf("Outis can't be reached: %v. Restart Outis, then ask again.", err)
	case outisRuns(configPath):
		return "Outis runs, but assistants can't connect to it. Its Settings page says why. Restart Outis, then ask again."
	}
	return notRunning
}

// linkConn reads through the buffer that took the first line.
type linkConn struct {
	stallGuard
	in *bufio.Reader
}

func (c linkConn) Read(b []byte) (int, error) { return c.in.Read(b) }
