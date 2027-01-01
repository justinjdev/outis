// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/mcpserver"
)

// shortDir is a temporary folder whose path leaves room for a socket, which
// t.TempDir on macOS does not.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "o")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func listening(t *testing.T, config string) *link {
	t.Helper()
	l := startLink(mcpserver.Options{ConfigPath: config})
	if err := l.problem(); err != nil {
		l.close()
		t.Fatal(err)
	}
	return l
}

func retryQuickly(t *testing.T) {
	old := linkRetry
	t.Cleanup(func() { linkRetry = old })
	linkRetry = 20 * time.Millisecond
}

func TestLinkFileIsPrivateAndGoes(t *testing.T) {
	config := filepath.Join(shortDir(t), "config.yaml")
	l := listening(t, config)
	st, err := os.Lstat(linkPath(config))
	if err != nil || st.Mode().Type() != os.ModeSocket || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st, err)
	}
	second := startLink(mcpserver.Options{ConfigPath: config})
	if err := second.problem(); !errors.Is(err, errLinkTaken) {
		t.Errorf("a second Outis: %v", err)
	}
	second.close()
	conn, err := dialLink(config, linkHello{})
	if err != nil {
		t.Fatalf("the first one no longer answers: %v", err)
	}
	done := make(chan struct{})
	go func() { l.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("an open connection keeps Outis from closing")
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Error("the connection is still open")
	}
	if _, err := os.Lstat(linkPath(config)); !os.IsNotExist(err) {
		t.Errorf("left behind: %v", err)
	}
}

func TestLinkReplacesOnlyADeadSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), linkFile)
	dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	dead.SetUnlinkOnClose(false)
	_ = dead.Close()
	ln, err := listenLink(path)
	if err != nil {
		t.Fatalf("a leftover socket: %v", err)
	}
	_ = ln.Close()

	target := filepath.Join(shortDir(t), "precious")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, put := range map[string]func(string) error{
		"file":           func(p string) error { return os.WriteFile(p, []byte("keep"), 0o600) },
		"folder":         func(p string) error { return os.Mkdir(p, 0o700) },
		"link":           func(p string) error { return os.Symlink(target, p) },
		"link to socket": func(p string) error { return os.Symlink(path, p) },
	} {
		p := filepath.Join(shortDir(t), linkFile)
		if err := put(p); err != nil {
			t.Logf("%s: %v", name, err) // Windows may not allow links
			continue
		}
		if _, err := listenLink(p); err == nil || !strings.Contains(err.Error(), "in the way") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
		if _, err := dialLink(filepath.Join(filepath.Dir(p), "config.yaml"), linkHello{}); err == nil {
			t.Errorf("connected through a %s", name)
		}
	}
}

func TestLinkSaysWhenItNoLongerAnswers(t *testing.T) {
	config := filepath.Join(shortDir(t), "config.yaml")
	l := listening(t, config)
	defer l.close()
	if err := l.problem(); err != nil {
		t.Errorf("while it listens: %v", err)
	}
	if err := os.Remove(linkPath(config)); err != nil {
		t.Fatal(err)
	}
	if err := l.problem(); err == nil || !strings.Contains(err.Error(), "Restart Outis") {
		t.Errorf("without its file: %v", err)
	}
	l.close()
	if l.problem() == nil {
		t.Error("closed, and it says nothing")
	}
}

// An Outis that closes must not take away the socket of one that took over.
func TestLinkLeavesAnothersFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not let the open lock file be removed, so no other Outis can take over")
	}
	config := filepath.Join(shortDir(t), "config.yaml")
	one := listening(t, config)
	for _, name := range []string{linkFile, linkLock} {
		if err := os.Remove(filepath.Join(filepath.Dir(config), name)); err != nil {
			t.Fatal(err)
		}
	}
	two := listening(t, config)
	defer two.close()
	one.close()
	conn, err := dialLink(config, linkHello{})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
}

func TestLinkSaysWhenThePathIsTooLong(t *testing.T) {
	_, err := listenLink(filepath.Join(shortDir(t), strings.Repeat("x", 120), linkFile))
	if err == nil || !strings.Contains(err.Error(), "too long") || strings.Contains(err.Error(), "\n") {
		t.Errorf("%v", err)
	}
}

func TestLinkRefusesAStrangeOpening(t *testing.T) {
	defer func(d time.Duration) { linkWait = d }(linkWait)
	linkWait = 200 * time.Millisecond
	config := filepath.Join(shortDir(t), "config.yaml")
	l := listening(t, config)
	defer l.close()
	for name, line := range map[string]string{
		"silence": "", "other": "GET / HTTP/1.1\r\n", "no version": "{}\n", "another version": `{"outis":2}` + "\n",
		"endless": strings.Repeat("x", 2*maxHello), "half": `{"outis":1`,
	} {
		conn, err := net.Dial("unix", linkPath(config))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, line)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		got, err := bufio.NewReader(conn).ReadString('\n')
		var late net.Error
		if strings.Contains(name, "version") { // told which one answers
			if got != `{"outis":1}`+"\n" {
				t.Errorf("%s: %q, %v", name, got, err)
			}
		} else if got != "" || err == nil || errors.As(err, &late) && late.Timeout() {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		_ = conn.Close()
	}
}

// Of two Outis on one folder the second takes over when the first closes.
func TestLinkTakesOver(t *testing.T) {
	retryQuickly(t)
	var logged lockedBuffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	config := filepath.Join(shortDir(t), "config.yaml")
	one := listening(t, config)
	two := startLink(mcpserver.Options{ConfigPath: config})
	defer two.close()
	time.Sleep(200 * time.Millisecond) // some tries
	if err := two.problem(); !errors.Is(err, errLinkTaken) || logged.String() != "" {
		t.Fatalf("while the first runs: %v, logged %q", err, logged.String())
	}
	one.close()
	waitUntil(t, "the second answers", func() bool { return two.problem() == nil })
	conn, err := dialLink(config, linkHello{})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	waitUntil(t, "it says so", func() bool { return strings.Count(logged.String(), "can connect to this Outis now") == 1 })
}

// Closing while it waits for its turn ends the waiting and takes nothing.
func TestLinkClosesWhileItWaits(t *testing.T) {
	retryQuickly(t)
	config := filepath.Join(shortDir(t), "config.yaml")
	one := listening(t, config)
	two := startLink(mcpserver.Options{ConfigPath: config})
	two.close()
	one.close()
	time.Sleep(50 * time.Millisecond)
	if outisRuns(config) {
		t.Error("the lock is still held")
	}
}

// The other Outis closes just when this one does, so this one gets the socket
// after it stopped.
func TestLinkTakenWhileClosingIsGivenBack(t *testing.T) {
	path := linkPath(filepath.Join(shortDir(t), "config.yaml"))
	l := &link{path: path}
	l.ctx, l.stop = context.WithCancel(t.Context())
	l.stop()
	l.conns.Go(func() { _ = l.listen() })
	done := make(chan struct{})
	go func() { l.conns.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still listens after it was closed")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is left: %v", err)
	}
	if release, ok, err := holdLinkLock(path); !ok || err != nil {
		t.Errorf("the lock is kept: %v", err)
	} else {
		release()
	}
}

// Many start at once over a socket that a crash left behind: one listens.
func TestOnlyOneLinkReplacesADeadSocket(t *testing.T) {
	for range 10 {
		config := filepath.Join(shortDir(t), "config.yaml")
		dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: linkPath(config), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		dead.SetUnlinkOnClose(false)
		_ = dead.Close()
		links := make([]*link, 6)
		var wg sync.WaitGroup
		for i := range links {
			wg.Go(func() { links[i] = startLink(mcpserver.Options{ConfigPath: config}) })
		}
		wg.Wait()
		n := 0
		for _, l := range links {
			if l.problem() == nil {
				n++
			}
		}
		for _, l := range links {
			l.close()
		}
		if n != 1 {
			t.Fatalf("%d think they listen", n)
		}
	}
}

func TestLinkTakesAFewChats(t *testing.T) {
	config := filepath.Join(shortDir(t), "config.yaml")
	l := listening(t, config)
	defer l.close()
	var conns []io.Closer
	for range maxLinks {
		conn, err := dialLink(config, linkHello{})
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	_, err := dialLink(config, linkHello{})
	if err == nil || !strings.Contains(whyUnreachable(config, err), "already has 16 chats") {
		t.Errorf("one more: %v", err)
	}
	_ = conns[0].Close()
	waitUntil(t, "there is room again", func() bool {
		conn, err := dialLink(config, linkHello{})
		if err == nil {
			conns = append(conns, conn)
		}
		return err == nil
	})
	for _, c := range conns {
		_ = c.Close()
	}
}

// Only when nobody listens does the person read that Outis isn't running.
func TestWhyOutisCannotBeReached(t *testing.T) {
	defer func(d time.Duration) { linkWait = d }(linkWait)
	linkWait = 200 * time.Millisecond
	said := func(config string) string {
		t.Helper()
		conn, err := dialLink(config, linkHello{})
		if err == nil {
			_ = conn.Close()
			t.Fatal("connected")
		}
		return whyUnreachable(config, err)
	}
	want := func(config, text string) {
		t.Helper()
		if got := said(config); !strings.Contains(got, text) || text != notRunning && strings.Contains(got, "isn't running") {
			t.Errorf("%q, want %q", got, text)
		}
	}
	folder := func() string { return filepath.Join(shortDir(t), "config.yaml") }
	answers := func(line string) string {
		config := folder()
		ln, err := net.Listen("unix", linkPath(config))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = bufio.NewReader(conn).ReadString('\n')
				_, _ = io.WriteString(conn, line)
				if line != "" {
					_ = conn.Close()
				}
			}
		}()
		return config
	}

	empty := folder()
	want(empty, notRunning)
	if left, _ := os.ReadDir(filepath.Dir(empty)); len(left) != 0 {
		t.Errorf("looking made %v", left)
	}
	crashed := folder()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: linkPath(crashed), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()
	want(crashed, notRunning)
	if err := os.WriteFile(filepath.Join(filepath.Dir(crashed), linkLock), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want(crashed, notRunning)

	noSocket := folder() // as on a disk that holds none
	release, ok, err := holdLinkLock(linkPath(noSocket))
	if err != nil || !ok {
		t.Fatal(err)
	}
	defer release()
	want(noSocket, "Its Settings page says why")

	taken := folder()
	if err := os.WriteFile(linkPath(taken), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want(taken, "another file is in the place")
	want(answers(`{"outis":2}`+"\n"), "Update both")
	want(answers(""), "doesn't answer. Restart Outis")
	want(answers("what\n"), "doesn't answer. Restart Outis")
	want(answers(`{"outis":1,"problem":"Made up."}`+"\n"), "Made up.")
	want(filepath.Join(shortDir(t), strings.Repeat("x", 120), "config.yaml"), "too long")

	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		config := folder()
		defer listening(t, config).close()
		if err := os.Chmod(linkPath(config), 0); err != nil {
			t.Fatal(err)
		}
		want(config, "same user")
	}
}
