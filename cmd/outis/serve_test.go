// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/web"
)

func TestServeStartupErrors(t *testing.T) {
	e := newCLIEnv(t, "")
	_ = os.WriteFile(e.cfgPath, []byte("profiles: [oops"), 0o600)
	out, err := runCLI(t, "", "--config", e.cfgPath, "--brokers", filepath.Join(t.TempDir(), "missing.yaml"), "serve")
	if err == nil || !strings.Contains(err.Error(), "failed to load brokers") {
		t.Errorf("serve with a missing broker file: %v", err)
	}
	mustContain(t, out, "Config exists but failed to load", "setup wizard")
}

// serve runs until Ctrl+C, then shuts down cleanly.
func TestServeUntilInterrupted(t *testing.T) {
	requireInterrupt(t)
	orig := web.OpenBrowser
	t.Cleanup(func() { web.OpenBrowser = orig })
	web.OpenBrowser = func(string) {}

	e := newCLIEnv(t, manualConfig)
	port := strconv.Itoa(freeTCPPort(t))
	done := make(chan error, 1)
	var out string
	go func() {
		var err error
		out, err = e.run(t, "", "serve", "--port", port)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get("http://127.0.0.1:" + port + "/")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve never came up: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	interruptSelf(t)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve didn't stop on SIGINT")
	}
	mustContain(t, out, "Starting Outis web UI", "Shutting down...")
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}
