// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxUnanswered is how many requests of one chat Outis works on at a time. The
// SDK itself queues without a limit.
const maxUnanswered = 32

// paced makes a connection wait with the next request while maxUnanswered are
// open. The answers to Outis's own questions come in on the same line, so while
// one of those is open it reads on, and refuses the requests that are too many.
type paced struct{ mcp.Transport }

func (t paced) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	c := &pacedConn{Connection: conn, asked: map[jsonrpc.ID]bool{}}
	c.changed = sync.NewCond(&c.mu)
	return c, nil
}

type pacedConn struct {
	mcp.Connection

	mu         sync.Mutex
	changed    *sync.Cond
	unanswered int
	asked      map[jsonrpc.ID]bool // Outis's questions
	closed     bool
}

func (c *pacedConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	for {
		msg, err := c.Connection.Read(ctx)
		if err != nil {
			return nil, err
		}
		switch msg := msg.(type) {
		case *jsonrpc.Response:
			c.mu.Lock()
			delete(c.asked, msg.ID)
			c.mu.Unlock()
		case *jsonrpc.Request:
			if !msg.IsCall() {
				break
			}
			taken, err := c.take()
			if err != nil {
				return nil, err
			}
			if !taken {
				if err := c.Connection.Write(ctx, &jsonrpc.Response{ID: msg.ID, Error: &jsonrpc.Error{
					Code: jsonrpc.CodeInternalError, Message: "Too many requests at once. Nothing was done. Wait for the others, then try again.",
				}}); err != nil {
					return nil, err
				}
				continue
			}
		}
		return msg, nil
	}
}

// take waits for room for one more request. It reports false when there is none
// and waiting would keep an answer from Outis.
func (c *pacedConn) take() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.unanswered >= maxUnanswered && len(c.asked) == 0 && !c.closed {
		c.changed.Wait()
	}
	if c.closed {
		return false, io.EOF
	}
	if c.unanswered >= maxUnanswered {
		return false, nil
	}
	c.unanswered++
	return true, nil
}

// Write sees one answer to each request, also to one that was cancelled.
func (c *pacedConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() {
		c.mu.Lock()
		c.asked[req.ID] = true
		c.mu.Unlock()
		c.changed.Broadcast()
	}
	err := c.Connection.Write(ctx, msg)
	c.mu.Lock()
	if _, ok := msg.(*jsonrpc.Response); ok {
		c.unanswered--
	}
	if err != nil && ctx.Err() == nil {
		c.closed = true // the SDK writes no more answers
	}
	c.mu.Unlock()
	c.changed.Broadcast()
	return err
}

func (c *pacedConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.changed.Broadcast()
	return c.Connection.Close()
}
