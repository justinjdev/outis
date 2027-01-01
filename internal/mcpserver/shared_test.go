// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// beside is another connection to the Outis that s stands for.
func beside(t *testing.T, s *Service, profileID string) *Service {
	t.Helper()
	opts := s.opts
	opts.Store, opts.Jobs, opts.ProfileID = s.store, s.jobs, profileID
	o, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// A send belongs to Outis, not to the chat that asked for it.
func TestASendOutlivesItsConnection(t *testing.T) {
	relay := smtptest.Start(t)
	outis := lettersService(t, relay)
	changeConfig(t, outis, func(c *config.Config) { c.Options.RateLimitMs = 300 })
	one, two := beside(t, outis, "alice"), beside(t, outis, "alice")
	cs, _ := boxes(t, one, func() string { return "Send" })
	if out, problem := callTool(t, cs, "send_letters", nil); out["started"] != true {
		t.Fatalf("send_letters = %v %s", out, problem)
	}
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	if n := len(relay.Data()); n == 3 {
		t.Fatal("all letters were out before the connection closed, so this shows nothing")
	}
	other, _ := boxes(t, two, func() string { t.Error("asked while one send runs"); return "" })
	if out, problem := callTool(t, other, "get_letters", nil); out["sending"] == nil || out["sending"].(m)["status"] != "running" {
		t.Errorf("the other connection sees %v %s", out["sending"], problem)
	}
	if _, problem := callTool(t, other, "send_letters", nil); !strings.Contains(problem, "A send is running right now") {
		t.Errorf("a second send: %s", problem)
	}
	waitForSend(t, outis)
	rows, err := outis.store.GetAllRequests("alice")
	if err != nil || len(rows) != 3 || len(relay.Data()) != 3 {
		t.Errorf("%d rows, %d letters, %v", len(rows), len(relay.Data()), err)
	}
	if err := two.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := outis.store.GetAllRequests("alice"); err != nil {
		t.Errorf("closing a connection closed the history: %v", err)
	}
}

func TestStopReachesOnlyItsOwnProfile(t *testing.T) {
	outis := testService(t)
	alice, _ := outis.jobs.CreateIfNoActive(1, "alice")
	bob, _ := outis.jobs.CreateIfNoActive(1, "bob")
	if out, err := beside(t, outis, "alice").stopLetters(); err != nil || out["stopped"] != true {
		t.Errorf("%v, %v", out, err)
	}
	if alice.GetStatus() != actions.JobStatusCancelled || bob.GetStatus() != actions.JobStatusRunning {
		t.Errorf("alice %s, bob %s", alice.GetStatus(), bob.GetStatus())
	}
	if err := os.WriteFile(outis.opts.ConfigPath, []byte("profiles: [oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := outis.stopLetters(); err == nil || bob.GetStatus() != actions.JobStatusCancelled {
		t.Errorf("with a broken config: %v, bob %s", err, bob.GetStatus())
	}
}

// Each chat has its own batch.
func TestConnectionsHaveTheirOwnBatch(t *testing.T) {
	outis := testService(t)
	one, two := beside(t, outis, "alice"), beside(t, outis, "alice")
	id := beginTestBatch(t, one, prepareInput{BrokerIDs: []string{"one"}})
	if _, err := two.authorize(id); err == nil {
		t.Error("one chat works in another's batch")
	}
	_ = one.Close()
	beginTestBatch(t, two, prepareInput{BrokerIDs: []string{"one"}})
}

func testTool(s *Service, name string, fn func(context.Context, emptyInput) (map[string]any, error)) {
	addTool(s, name, "", &jsonschema.Schema{Type: "object"}, true, false, func(ctx context.Context, _ *mcp.CallToolRequest, in emptyInput) (*mcp.CallToolResult, map[string]any, error) {
		out, err := fn(ctx, in)
		return nil, out, err
	})
}

// A long scan holds one chat's lock, and closing cuts it short.
func TestALongCallHoldsOnlyItsOwnConnection(t *testing.T) {
	outis := testService(t)
	one, two := beside(t, outis, "alice"), beside(t, outis, "alice")
	started := make(chan struct{})
	testTool(one, "test_long", func(ctx context.Context, _ emptyInput) (map[string]any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	a, b := connect(t, one, "", nil), connect(t, two, "", nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = a.CallTool(context.Background(), &mcp.CallToolParams{Name: "test_long"})
	}()
	<-started
	if _, problem := callTool(t, b, "get_status", nil); problem != "" {
		t.Error(problem)
	}
	begun := time.Now()
	_ = one.Close()
	<-done
	if d := time.Since(begun); d > 5*time.Second {
		t.Errorf("closing took %v", d)
	}
}

func TestAMistakeInAToolIsAnError(t *testing.T) {
	s := testService(t)
	testTool(s, "test_panic", func(context.Context, emptyInput) (map[string]any, error) { panic("made up") })
	cs := connect(t, s, "", nil)
	if _, problem := callTool(t, cs, "test_panic", nil); !strings.Contains(problem, "mistake") || strings.Contains(problem, "made up") {
		t.Errorf("%s", problem)
	}
	if _, problem := callTool(t, cs, "get_status", nil); problem != "" {
		t.Errorf("afterwards: %s", problem)
	}
}

// With no Outis to connect to, the same tools are listed and none does anything.
func TestAbsentListsTheSameTools(t *testing.T) {
	real := testService(t)
	absent := NewAbsent(func() string { return "nobody home" })
	tools := func(s *Service) (string, []*mcp.Tool, *mcp.ClientSession) {
		cs := connect(t, s, "", nil)
		list, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(list.Tools)
		return string(b), list.Tools, cs
	}
	want, _, _ := tools(real)
	got, list, cs := tools(absent)
	if got != want {
		t.Error("another list of tools")
	}
	samples := goodSamples()
	for _, tool := range list {
		if out, problem := callTool(t, cs, tool.Name, samples[tool.Name][0]); !strings.Contains(problem, "nobody home") {
			t.Errorf("%s: %v %s", tool.Name, out, problem)
		}
	}
	if err := absent.Close(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(history.DBPathFor(config.DefaultConfigPath())); !os.IsNotExist(err) {
		t.Errorf("it wrote a history: %v", err)
	}
}
