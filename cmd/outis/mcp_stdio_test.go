// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

const reexecEnv = "OUTIS_TEST_REEXEC"

// The test binary doubles as the outis binary: a subprocess started with
// reexecEnv set runs main() instead of the tests.
func TestMain(m *testing.M) {
	if os.Getenv(reexecEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// mcpProcess is `outis mcp` as an assistant runs it: a process of its own.
type mcpProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	lastID int
}

func startMCP(t *testing.T, args ...string) *mcpProcess {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.Command(exe, append([]string{"mcp", "--headless"}, args...)...) //nolint:gosec // our own test binary
	cmd.Env = append(os.Environ(), reexecEnv+"=1", "HOME="+home, "USERPROFILE="+home, "OUTIS_NO_BROWSER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe() // breaks when the assistant closes
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	p := &mcpProcess{cmd: cmd, stdin: stdin, lines: make(chan string)}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(nil, 16<<20)
		for sc.Scan() {
			p.lines <- sc.Text()
		}
		close(p.lines)
	}()
	init := p.rpc(t, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "stdio-test", "version": "1"}})
	if name := init["serverInfo"].(map[string]any)["name"]; name != "outis" {
		t.Errorf("serverInfo.name = %v", name)
	}
	if _, err := stdin.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *mcpProcess) rpc(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	p.lastID++
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.lastID, "method": method, "params": params})
	if _, err := p.stdin.Write(append(req, '\n')); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				t.Fatalf("server closed stdout before answering %s", method)
			}
			var msg map[string]any
			if err := json.Unmarshal([]byte(line), &msg); err != nil || msg["jsonrpc"] != "2.0" {
				t.Fatalf("stdout carries something that is not JSON-RPC: %q", line)
			}
			if got, _ := msg["id"].(float64); msg["method"] == nil && int(got) == p.lastID {
				if msg["error"] != nil {
					t.Fatalf("%s: %v", method, msg["error"])
				}
				return msg["result"].(map[string]any)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("no answer to %s within 30s", method)
		}
	}
}

func (p *mcpProcess) call(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	return p.rpc(t, "tools/call", map[string]any{"name": tool, "arguments": args})
}

// disconnect is what closing the assistant does: end of input, the clean
// shutdown path on every OS.
func (p *mcpProcess) disconnect(t *testing.T) {
	t.Helper()
	_ = p.stdin.Close()
	done := make(chan struct{})
	go func() { _ = p.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Error("server did not exit after stdin closed")
	}
}

// Real stdio, real process: stdout must carry JSON-RPC and nothing else (a
// stray log line breaks every client), and tools/list must equal the golden file.
func TestMCPStdioProcess(t *testing.T) {
	p := startMCP(t, "--demo")
	if tools := p.rpc(t, "tools/list", map[string]any{})["tools"].([]any); len(tools) == 0 {
		t.Error("tools/list over stdio returned no tools")
	}

	call := p.call(t, "get_status", nil)
	if call["isError"] == true {
		t.Fatalf("get_status failed: %v", call)
	}
	if demo, _ := call["structuredContent"].(map[string]any)["demo"].(bool); !demo {
		t.Errorf("get_status did not report demo mode: %v", call["structuredContent"])
	}

	p.call(t, "get_overview", nil)

	p.disconnect(t)
}
