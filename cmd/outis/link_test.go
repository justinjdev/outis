// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

func TestLinkFileIsPrivateAndGoes(t *testing.T) {
	config := filepath.Join(shortDir(t), "config.yaml")
	l, err := startLink(mcpserver.Options{ConfigPath: config})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(linkPath(config))
	if err != nil || st.Mode().Type() != os.ModeSocket || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st, err)
	}
	if _, err := startLink(mcpserver.Options{ConfigPath: config}); !errors.Is(err, errLinkTaken) {
		t.Errorf("a second Outis: %v", err)
	}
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
	l, err := startLink(mcpserver.Options{ConfigPath: config})
	if err != nil {
		t.Fatal(err)
	}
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
	config := filepath.Join(shortDir(t), "config.yaml")
	one, err := startLink(mcpserver.Options{ConfigPath: config})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(linkPath(config)); err != nil {
		t.Fatal(err)
	}
	two, err := startLink(mcpserver.Options{ConfigPath: config})
	if err != nil {
		t.Fatal(err)
	}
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
	l, err := startLink(mcpserver.Options{ConfigPath: config})
	if err != nil {
		t.Fatal(err)
	}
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
		if got != "" || err == nil || errors.As(err, &late) && late.Timeout() {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		_ = conn.Close()
	}
}
