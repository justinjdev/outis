// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// wire is one end of a line-based connection in a test.
type wire struct {
	t    *testing.T
	conn io.ReadWriteCloser
	in   *bufio.Reader
}

func newWire(t *testing.T, conn io.ReadWriteCloser) *wire {
	return &wire{t, conn, bufio.NewReaderSize(conn, 1<<16)}
}

func (w *wire) say(line string) {
	w.t.Helper()
	if _, err := io.WriteString(w.conn, line+"\n"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *wire) hear() map[string]any {
	w.t.Helper()
	got := make(chan string, 1)
	go func() { line, _ := w.in.ReadString('\n'); got <- line }()
	select {
	case line := <-got:
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			w.t.Fatalf("heard %q: %v", line, err)
		}
		return m
	case <-time.After(10 * time.Second):
		w.t.Fatal("nothing arrived")
		return nil
	}
}

// testBridge runs a bridge between a made-up assistant and made-up servers.
type testBridge struct {
	*wire             // the assistant's end
	outis  chan *wire // each connection to Outis that the bridge opens
	absent chan *wire
	mu     sync.Mutex
	up     bool
}

func (b *testBridge) running(up bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.up = up
}

func startBridge(t *testing.T) *testBridge {
	t.Helper()
	near, far := net.Pipe()
	b := &testBridge{wire: newWire(t, near), outis: make(chan *wire, 9), absent: make(chan *wire, 9)}
	pipe := func(to chan *wire) io.ReadWriteCloser {
		a, c := net.Pipe()
		to <- newWire(t, c)
		return a
	}
	real := &bridge{out: far, dial: func() (io.ReadWriteCloser, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if !b.up {
			return nil, errors.New("nobody there")
		}
		return pipe(b.outis), nil
	}, absent: func() io.ReadWriteCloser { return pipe(b.absent) }}
	done := make(chan error, 1)
	go func() { done <- real.run(context.Background(), far) }()
	t.Cleanup(func() {
		_ = near.Close()
		if err := <-done; err != nil && !errors.Is(err, io.ErrClosedPipe) {
			t.Error(err)
		}
	})
	return b
}

const (
	initLine  = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"clientInfo":{"name":"made-up"}}}`
	readyLine = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
)

func (w *wire) wantID(m map[string]any, id any) {
	w.t.Helper()
	if m["id"] != id {
		w.t.Fatalf("got %v, want the ID %v", m, id)
	}
}

// The opening is repeated to a new connection and its answer kept back, and a
// request that was under way fails instead of being sent again.
func TestBridgeMovesToANewConnection(t *testing.T) {
	b := startBridge(t)
	b.running(true)
	b.say(initLine)
	one := <-b.outis
	one.wantID(one.hear(), 0.0)
	one.say(`{"jsonrpc":"2.0","id":0,"result":{}}`)
	b.wantID(b.hear(), 0.0)
	b.say(readyLine)
	one.hear()
	b.say(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_email"}}`)
	one.wantID(one.hear(), 1.0)
	_ = one.conn.Close()
	failed := b.hear()
	b.wantID(failed, 1.0)
	if e, _ := failed["error"].(map[string]any); e == nil || !strings.Contains(e["message"].(string), "unknown") || !strings.Contains(e["message"].(string), "get_progress") {
		t.Errorf("the call under way: %v", failed)
	}

	b.say(`{"jsonrpc":"2.0","id":2,"method":"tools/call"}`)
	two := <-b.outis
	again := two.hear()
	if again["method"] != "initialize" || again["id"] == 0.0 || again["params"].(map[string]any)["clientInfo"] == nil {
		t.Fatalf("the repeated opening: %v", again)
	}
	id, _ := json.Marshal(again["id"])
	two.say(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":{}}`)
	if m := two.hear(); m["method"] != "notifications/initialized" {
		t.Fatalf("then %v", m)
	}
	two.wantID(two.hear(), 2.0) // not 1, which may have sent mail
	two.say(`{"jsonrpc":"2.0","id":2,"result":{}}`)
	b.wantID(b.hear(), 2.0) // and not the opening's answer
}

// The newer protocol has no opening to repeat.
func TestBridgeRepeatsNothingWithoutAnOpening(t *testing.T) {
	b := startBridge(t)
	b.running(true)
	for id := range 2 {
		b.say(`{"jsonrpc":"2.0","id":"` + string(rune('a'+id)) + `","method":"tools/list"}`)
		one := <-b.outis
		if m := one.hear(); m["method"] != "tools/list" {
			t.Fatalf("heard %v", m)
		}
		_ = one.conn.Close()
		b.wantID(b.hear(), string(rune('a'+id)))
	}
}

// While there is no Outis the stand-in answers, and each request tries again.
func TestBridgeFindsOutisOnceItRuns(t *testing.T) {
	b := startBridge(t)
	b.say(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	absent := <-b.absent
	absent.wantID(absent.hear(), 1.0)
	absent.say(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	b.hear()
	b.running(true)
	b.say(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	one := <-b.outis
	one.wantID(one.hear(), 2.0)
	b.running(false)
	_ = one.conn.Close()
	b.wantID(b.hear(), 2.0)
	b.say(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	absent.wantID(absent.hear(), 3.0) // the same stand-in
}

// Each connection numbers its questions from 1. An answer to the old one must
// never count for the new one.
func TestBridgeKeepsQuestionsApart(t *testing.T) {
	b := startBridge(t)
	b.running(true)
	ask := func(id string) (*wire, string) {
		b.say(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call"}`)
		w := <-b.outis
		w.hear()
		w.say(`{"jsonrpc":"2.0","id":1,"method":"elicitation/create","params":{"message":"Send?"}}`)
		q := b.hear()
		seen, _ := q["id"].(string)
		if q["method"] != "elicitation/create" || seen == "" || q["params"].(map[string]any)["message"] != "Send?" {
			t.Fatalf("question: %v", q)
		}
		return w, seen
	}
	one, old := ask("1")
	_ = one.conn.Close()
	for range 2 { // the question is taken back, the call fails
		if m := b.hear(); m["method"] == "notifications/cancelled" {
			if m["params"].(map[string]any)["requestId"] != old {
				t.Errorf("took back %v, not %s", m, old)
			}
		} else {
			b.wantID(m, 1.0)
		}
	}
	two, fresh := ask("2")
	if fresh == old {
		t.Fatal("the same ID twice")
	}
	b.say(`{"jsonrpc":"2.0","id":"` + old + `","result":{"action":"accept"}}`)
	b.say(`{"jsonrpc":"2.0","id":"` + fresh + `","result":{"action":"decline"}}`)
	m := two.hear()
	two.wantID(m, 1.0)
	if m["result"].(map[string]any)["action"] != "decline" {
		t.Errorf("the old answer reached the new question: %v", m)
	}
	two.say(`{"jsonrpc":"2.0","id":2,"method":"elicitation/create","params":{}}`)
	last := b.hear()["id"]
	two.say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	if m := b.hear(); m["params"].(map[string]any)["requestId"] != last {
		t.Errorf("Outis took back %v, want %v", m, last)
	}
}

func TestBridgePassesLongLinesWhole(t *testing.T) {
	b := startBridge(t)
	b.running(true)
	long := strings.Repeat("x", 10<<20)
	go func() {
		_, _ = io.WriteString(b.conn, `{"jsonrpc":"2.0","id":1,"method":"m","params":{"text":"`+long+"\"}}\n")
	}()
	one := <-b.outis
	if m := one.hear(); m["params"].(map[string]any)["text"] != long {
		t.Error("cut on the way to Outis")
	}
	go func() { _, _ = io.WriteString(one.conn, `{"jsonrpc":"2.0","id":1,"result":{"text":"`+long+"\"}}\n") }()
	if m := b.hear(); m["result"].(map[string]any)["text"] != long {
		t.Error("cut on the way back")
	}
	if _, err := readLine(bufio.NewReader(strings.NewReader(strings.Repeat("x", maxLine+1) + "\n"))); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("no limit: %v", err)
	}
}

func TestBridgeRefusesWhatIsNoMessage(t *testing.T) {
	b := startBridge(t)
	b.running(true)
	for _, line := range []string{"hello", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, `{}`, `{"jsonrpc":"2.0"`} {
		b.say(line)
		if m := b.hear(); m["error"] == nil || m["id"] != nil {
			t.Errorf("%s: %v", line, m)
		}
	}
	b.say(`{"jsonrpc":"2.0","id":1,"method":"ping"}`) // and goes on
	one := <-b.outis
	one.wantID(one.hear(), 1.0)
}
