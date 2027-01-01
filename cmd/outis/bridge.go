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
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// maxLine is the longest message passed on, in bytes: what the MCP SDK reads.
const maxLine = 16 << 20

const resultUnknown = "Outis stopped before it answered, so the result is unknown. Before trying again, check with get_progress or get_overview what was done."

// bridge passes messages between an assistant and the running Outis, a line
// each. Outis may stop and start meanwhile: the assistant's opening messages are
// repeated to each new connection, and while there is none, absent answers.
//
// A request is never sent twice. It may have sent mail, so when its connection
// ends the assistant is told that the result is unknown.
type bridge struct {
	out    io.Writer
	dial   func() (io.ReadWriteCloser, error)
	absent func() io.ReadWriteCloser // another server, in this process

	outMu sync.Mutex

	mu     sync.Mutex
	outis  *farEnd // nil while there is no connection
	idle   *farEnd // absent's, once needed
	count  int
	first  map[string]json.RawMessage // the assistant's initialize request
	second []byte                     // and the notification that it is ready
	closed bool
}

// farEnd is one connection to a server.
type farEnd struct {
	conn     io.ReadWriteCloser
	name     string                     // tells its requests apart from another connection's
	waiting  map[string]json.RawMessage // the assistant's requests it has not answered, by ID
	asked    map[string]json.RawMessage // its own requests to the assistant, by the ID the assistant sees
	opening  chan struct{}              // filled when it answers the repeated initialize
	gone     chan struct{}
	goneOnce sync.Once
}

// envelope is what the bridge reads of a message.
type envelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func (m envelope) hasID() bool { return len(m.ID) > 0 && string(m.ID) != "null" }

// run passes messages on until in ends or ctx does.
func (b *bridge) run(ctx context.Context, in io.Reader) error {
	defer b.close()
	lines, failed := make(chan []byte), make(chan error, 1)
	go func() {
		r := bufio.NewReaderSize(in, 64<<10)
		for {
			line, err := readLine(r)
			if len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				failed <- err
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case line := <-lines:
			b.fromAssistant(line)
		case err := <-failed:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// readLine returns the next line without its end, also a last one that has none.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			return nil, fmt.Errorf("a message is longer than %d MiB", maxLine>>20)
		}
		line = append(line, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return bytes.TrimSpace(line), err
		}
	}
}

func (b *bridge) fromAssistant(line []byte) {
	var m envelope
	if json.Unmarshal(line, &m) != nil || m.Method == "" && !m.hasID() {
		// passed on, it would end the connection
		b.fail(json.RawMessage("null"), -32600, "Outis takes one JSON-RPC message a line, and no batches.")
		return
	}
	if m.Method == "" {
		b.answer(m, line)
		return
	}
	if !m.hasID() {
		b.mu.Lock()
		to := b.current()
		switch m.Method {
		case "notifications/initialized":
			b.second = line
		case "notifications/cancelled": // it waits for no answer any more
			var n struct {
				Params struct {
					RequestID json.RawMessage `json:"requestId"`
				} `json:"params"`
			}
			if json.Unmarshal(line, &n) == nil && to != nil {
				delete(to.waiting, string(n.Params.RequestID))
			}
		}
		b.mu.Unlock()
		if to != nil {
			b.send(to, line)
		}
		return
	}
	to := b.connected()
	b.mu.Lock()
	if m.Method == "initialize" {
		var whole map[string]json.RawMessage
		_ = json.Unmarshal(line, &whole)
		b.first, b.second = whole, nil
	}
	select {
	case <-to.gone: // just now: nothing was sent
		b.mu.Unlock()
		b.fail(m.ID, -32603, "Outis stopped before this reached it. Nothing was done. Try again.")
		return
	default:
	}
	to.waiting[string(m.ID)] = m.ID
	b.mu.Unlock()
	b.send(to, line)
}

// answer takes the assistant's answer to the connection that asked. That of one
// that is gone is dropped.
func (b *bridge) answer(m envelope, line []byte) {
	b.mu.Lock()
	var to *farEnd
	var id json.RawMessage
	for _, f := range []*farEnd{b.outis, b.idle} {
		if f != nil && f.asked[string(m.ID)] != nil {
			to, id = f, f.asked[string(m.ID)]
			delete(f.asked, string(m.ID))
		}
	}
	b.mu.Unlock()
	if to == nil {
		return
	}
	if line = withID(line, id); line != nil {
		b.send(to, line)
	}
}

// current is where messages go now. The caller holds b.mu.
func (b *bridge) current() *farEnd {
	if b.outis != nil {
		return b.outis
	}
	return b.idle
}

// connected is where a request goes: to Outis, tried again when there is no
// connection, or to absent. Only the goroutine of run calls it.
func (b *bridge) connected() *farEnd {
	b.mu.Lock()
	outis, idle := b.outis, b.idle
	b.mu.Unlock()
	if outis != nil {
		return outis
	}
	if conn, err := b.dial(); err == nil {
		f := b.open(conn)
		if b.repeatOpening(f) && b.use(f) {
			return f
		}
		b.end(f)
	}
	if idle == nil {
		idle = b.open(b.absent())
		b.repeatOpening(idle)
		b.mu.Lock()
		b.idle = idle
		b.mu.Unlock()
	}
	return idle
}

// use makes f the connection to Outis, unless it ended already.
func (b *bridge) use(f *farEnd) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-f.gone:
		return false
	default:
		b.outis = f
		return true
	}
}

func (b *bridge) open(conn io.ReadWriteCloser) *farEnd {
	b.mu.Lock()
	b.count++
	f := &farEnd{
		conn: conn, name: fmt.Sprintf("outis-%d-", b.count), opening: make(chan struct{}, 1), gone: make(chan struct{}),
		waiting: map[string]json.RawMessage{}, asked: map[string]json.RawMessage{},
	}
	b.mu.Unlock()
	go b.fromFarEnd(f)
	return f
}

// repeatOpening introduces the assistant to a server it has not met. Before
// its initialize, and with a client that sends none, there is nothing to repeat.
func (b *bridge) repeatOpening(f *farEnd) bool {
	b.mu.Lock()
	first, second := maps.Clone(b.first), b.second
	b.mu.Unlock()
	if first == nil {
		return true
	}
	first["id"], _ = json.Marshal(f.name + "opening")
	line, err := json.Marshal(first)
	if err != nil || !b.send(f, line) {
		return false
	}
	select {
	case <-f.opening:
	case <-f.gone:
		return false
	case <-time.After(linkWait):
		return false
	}
	return second == nil || b.send(f, second)
}

// send writes a line to f, and ends it when that fails.
func (b *bridge) send(f *farEnd, line []byte) bool {
	if _, err := f.conn.Write(append(slices.Clip(line), '\n')); err != nil {
		b.end(f)
		return false
	}
	return true
}

func (b *bridge) fromFarEnd(f *farEnd) {
	defer b.end(f)
	r := bufio.NewReaderSize(f.conn, 64<<10)
	for {
		line, err := readLine(r)
		if len(line) > 0 && !b.toAssistant(f, line) {
			return
		}
		if err != nil {
			return
		}
	}
}

// toAssistant passes on a message of f. It reports false for one that is none.
func (b *bridge) toAssistant(f *farEnd, line []byte) bool {
	var m envelope
	if json.Unmarshal(line, &m) != nil {
		return false
	}
	switch {
	case m.Method == "" && string(m.ID) == `"`+f.name+`opening"`:
		select {
		case f.opening <- struct{}{}:
		default:
		}
		return true
	case m.Method == "":
		b.mu.Lock()
		_, ok := f.waiting[string(m.ID)]
		delete(f.waiting, string(m.ID))
		b.mu.Unlock()
		if !ok && m.hasID() { // the assistant was already told otherwise
			return true
		}
	case m.hasID(): // each connection counts from 1, so its IDs need its name
		id, _ := json.Marshal(f.name + strings.Trim(string(m.ID), `"`))
		b.mu.Lock()
		f.asked[string(id)] = m.ID
		b.mu.Unlock()
		if line = withID(line, id); line == nil {
			return false
		}
	case m.Method == "notifications/cancelled":
		line = b.cancelled(f, line)
	}
	b.write(line)
	return true
}

// cancelled names the request f takes back as the assistant knows it.
func (b *bridge) cancelled(f *farEnd, line []byte) []byte {
	var n struct {
		Params struct {
			RequestID json.RawMessage `json:"requestId"`
			Reason    string          `json:"reason,omitempty"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &n) != nil || len(n.Params.RequestID) == 0 {
		return line
	}
	id, _ := json.Marshal(f.name + strings.Trim(string(n.Params.RequestID), `"`))
	b.mu.Lock()
	delete(f.asked, string(id))
	b.mu.Unlock()
	return cancelLine(id, n.Params.Reason)
}

func cancelLine(id json.RawMessage, reason string) []byte {
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id, "reason": reason}})
	return line
}

// end closes f and tells the assistant about everything it left open.
func (b *bridge) end(f *farEnd) {
	f.goneOnce.Do(func() {
		_ = f.conn.Close()
		b.mu.Lock()
		close(f.gone)
		if b.outis == f {
			b.outis = nil
		}
		if b.idle == f {
			b.idle = nil
		}
		waiting, asked, closed := f.waiting, f.asked, b.closed
		f.waiting, f.asked = map[string]json.RawMessage{}, map[string]json.RawMessage{}
		b.mu.Unlock()
		if closed {
			return
		}
		for id := range asked {
			b.write(cancelLine(json.RawMessage(id), "Outis stopped."))
		}
		for _, id := range waiting {
			b.fail(id, -32603, resultUnknown)
		}
	})
}

func (b *bridge) close() {
	b.mu.Lock()
	b.closed = true
	open := []*farEnd{b.outis, b.idle}
	b.mu.Unlock()
	for _, f := range open {
		if f != nil {
			b.end(f)
		}
	}
}

func (b *bridge) fail(id json.RawMessage, code int, text string) {
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": text}})
	b.write(line)
}

func (b *bridge) write(line []byte) {
	b.outMu.Lock()
	defer b.outMu.Unlock()
	_, _ = b.out.Write(append(slices.Clip(line), '\n'))
}

// withID is line with another ID, or nil when it is no JSON object.
func withID(line []byte, id json.RawMessage) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(line, &m) != nil {
		return nil
	}
	m["id"] = id
	out, _ := json.Marshal(m)
	return out
}
