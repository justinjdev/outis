// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"strings"
	"testing"
	"time"
)

// The server speaks MCP on stdin/stdout. With stdin already at EOF it starts,
// finds no client, and shuts down without hanging.
func TestMCPServerStartsAndStopsOnEmptyStdin(t *testing.T) {
	e := newCLIEnv(t, manualConfig)
	done := make(chan struct{})
	go func() {
		defer close(done)
		out, err := e.run(t, "", "mcp", "--demo", "--headless")
		// EOF from the client is a normal way for the server to end.
		if err != nil && !strings.Contains(err.Error(), "EOF") && !strings.Contains(err.Error(), "closed") {
			t.Errorf("mcp --demo: %v\n%s", err, out)
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("outis mcp did not stop when stdin closed")
	}
}

// Only a person on the Automation page approves a batch.
func TestMCPHasNoApproveCommand(t *testing.T) {
	e := newCLIEnv(t, manualConfig)
	for _, sub := range []string{"approve", "pending"} {
		if _, err := e.run(t, "", "mcp", sub, "plan-1"); err == nil {
			t.Errorf("mcp %s ran", sub)
		}
	}
}
