// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const madeUpOpening = `{"jsonrpc":"2.0","id":"open","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"made-up","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`

// A client that sends far more than it reads gets every answer, late.
func TestLinkAnswersAFlood(t *testing.T) {
	const many = 150
	config := filepath.Join(shortDir(t), "config.yaml")
	l := listening(t, config)
	defer l.close()
	conn, err := dialLink(config, linkHello{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	go func() {
		_, _ = io.WriteString(conn, madeUpOpening)
		for i := range many {
			_, _ = fmt.Fprintf(conn, `{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`+"\n", i)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	in, seen := bufio.NewReader(conn), map[string]bool{}
	for len(seen) < many+1 {
		line, err := readLine(in)
		if err != nil {
			t.Fatalf("after %d answers: %v", len(seen), err)
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(line, &m); err != nil || m.Result == nil {
			t.Fatalf("%.200s: %v", line, err)
		}
		seen[string(m.ID)] = true
	}
}

// Closing Outis does not wait for a client that floods it and reads nothing.
func TestLinkClosesUnderAFlood(t *testing.T) {
	config := filepath.Join(shortDir(t), "config.yaml")
	l := listening(t, config)
	conn, err := dialLink(config, linkHello{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	go func() {
		_, _ = io.WriteString(conn, madeUpOpening+strings.Repeat(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n", 200))
	}()
	time.Sleep(200 * time.Millisecond)
	done := make(chan struct{})
	go func() { l.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it waits")
	}
}

// scripted is a connection whose messages the test hands over one at a time.
type scripted struct {
	in, out chan jsonrpc.Message
	gone    chan struct{}
}

func (s *scripted) Connect(context.Context) (mcp.Connection, error) { return s, nil }
func (s *scripted) SessionID() string                               { return "" }
func (s *scripted) Close() error                                    { close(s.gone); return nil }

func (s *scripted) Write(_ context.Context, m jsonrpc.Message) error { s.out <- m; return nil }

func (s *scripted) Read(context.Context) (jsonrpc.Message, error) {
	select {
	case m := <-s.in:
		return m, nil
	case <-s.gone:
		return nil, io.EOF
	}
}

func TestPacedStillHearsAnswers(t *testing.T) {
	ctx := context.Background()
	wire := &scripted{in: make(chan jsonrpc.Message, 100), out: make(chan jsonrpc.Message, 100), gone: make(chan struct{})}
	conn, err := paced{wire}.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := func(n int) jsonrpc.ID {
		v, err := jsonrpc.MakeID(float64(n))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	read := make(chan jsonrpc.Message, 100)
	go func() {
		defer close(read)
		for {
			m, err := conn.Read(ctx)
			if err != nil {
				return
			}
			read <- m
		}
	}()
	next := func() jsonrpc.Message {
		t.Helper()
		select {
		case m := <-read:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("nothing came through")
			return nil
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case m := <-read:
			t.Fatalf("came through: %v", m)
		case <-time.After(50 * time.Millisecond):
		}
	}
	for n := range maxUnanswered + 1 {
		wire.in <- &jsonrpc.Request{ID: id(n), Method: "made/up"}
	}
	for range maxUnanswered {
		next()
	}
	quiet() // the last one waits

	// a question of Outis's: now the line must be read on
	if err := conn.Write(ctx, &jsonrpc.Request{ID: id(1), Method: "elicitation/create"}); err != nil {
		t.Fatal(err)
	}
	<-wire.out
	if refused, _ := (<-wire.out).(*jsonrpc.Response); refused == nil || refused.ID != id(maxUnanswered) || refused.Error == nil {
		t.Errorf("the one too many: %v", refused)
	}
	wire.in <- &jsonrpc.Response{ID: id(1), Result: json.RawMessage("{}")}
	if answer, _ := next().(*jsonrpc.Response); answer == nil || answer.ID != id(1) {
		t.Errorf("the person's answer: %v", answer)
	}

	wire.in <- &jsonrpc.Request{ID: id(500), Method: "made/up"}
	quiet()
	if err := conn.Write(ctx, &jsonrpc.Response{ID: id(0), Result: json.RawMessage("{}")}); err != nil {
		t.Fatal(err)
	}
	if req, _ := next().(*jsonrpc.Request); req == nil || req.ID != id(500) {
		t.Errorf("after an answer: %v", req)
	}
	wire.in <- &jsonrpc.Request{ID: id(501), Method: "made/up"}
	quiet()
	_ = conn.Close()
	if m, ok := <-read; ok {
		t.Errorf("closed, and %v came through", m)
	}
}
