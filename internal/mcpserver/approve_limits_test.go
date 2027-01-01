// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A value that can't be encoded once gave every ask the same digest, so a yes
// to one counted for another.
func TestUnencodableAskIsRefused(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	a := testAsk()
	a.page = map[string]any{"x": math.NaN()}
	h.refused(t, a)
	h.want(t, "page that can't be encoded", 0, 0)
	if a, b := digest(math.NaN()), digest(math.NaN()); a == b {
		t.Error("two values that can't be encoded have the same digest")
	}
}

func TestAskMustStateItsFacts(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	h.answer = choose("Send")
	h.refused(t, ask{Kind: "reply", Title: "Outis: go ahead?", State: "s"})
	for name, strip := range map[string]func(*ask){
		"to":        func(a *ask) { a.To = " " },
		"from":      func(a *ask) { a.From = "" },
		"text":      func(a *ask) { a.Text = "\n" },
		"state":     func(a *ask) { a.State = "" },
		"companies": func(a *ask) { a.Kind, a.Companies = "batch", []string{""} },
		"count":     func(a *ask) { a.Kind = "letters" },
		"changes":   func(a *ask) { a.Kind = "settings" },
	} {
		a := testAsk()
		a.Details = []string{"email"}
		strip(&a)
		h.refused(t, a)
		h.want(t, "without "+name, 0, 0)
	}
}

// A no counts even when the action can't be worked out any more.
func TestNoIsReadBeforePlanning(t *testing.T) {
	h := newAskTool(t, newProtocol, byHand())
	state := h.open(t)
	approveAllPending(t, h.s)
	h.planErr = fmt.Errorf("settings changed")
	if out := h.call(t, answerWith(state, &mcp.ElicitResult{Action: "decline"})); out["declined"] != true {
		t.Fatalf("no: %v", out)
	}
	h.planErr = nil
	h.call(t, &mcp.CallToolParams{})
	if h.acted != 0 {
		t.Fatal("an unused page approval acted after a no")
	}
}

func TestSameAskIsNotBoxedAgainAfterANo(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	h.answer = choose("Don't send")
	h.call(t, &mcp.CallToolParams{})
	h.answer = choose("Send")
	opened := 0
	h.s.opts.OpenPage = func(string) (string, bool, error) { opened++; return "http://127.0.0.1:1/automation", true, nil }
	for range 3 {
		if out := h.call(t, &mcp.CallToolParams{}); out["declined"] != true || out["where"] != "page" {
			t.Fatalf("asked again: %v", out)
		}
	}
	h.want(t, "after a no", 0, 1)
	if h.boxes != 1 || opened != 0 {
		t.Fatalf("%d boxes and %d pages after one no", h.boxes, opened)
	}
	approveAllPending(t, h.s) // the person changed their mind
	h.call(t, &mcp.CallToolParams{})
	h.want(t, "approved on the page after a no", 1, 0)

	h.call(t, &mcp.CallToolParams{Arguments: map[string]any{"word": "other"}})
	h.want(t, "another ask", 2, 0)
}

func TestBoxesAndPagesAreLimited(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	opened := 0
	h.s.opts.OpenPage = func(string) (string, bool, error) { opened++; return "http://127.0.0.1:1/automation", true, nil }
	for range 30 {
		h.call(t, &mcp.CallToolParams{})
	}
	if h.boxes+opened > maxPrompts {
		t.Fatalf("%d boxes and %d pages in 30 calls", h.boxes, opened)
	}
	h.want(t, "still on the page", 0, 1)
	approveAllPending(t, h.s)
	h.call(t, &mcp.CallToolParams{})
	before := h.boxes
	h.call(t, &mcp.CallToolParams{})
	if h.acted != 1 || h.boxes != before+1 {
		t.Errorf("a yes does not lift the limit: acted %d, %d boxes more", h.acted, h.boxes-before)
	}
}

func TestPreviewsDoNotBlockOtherAsks(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	ctx := context.Background()
	var ids []string
	for range 25 {
		out, err := h.s.prepare(ctx, prepareInput{BrokerIDs: []string{"one"}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, out["batch_id"].(string))
	}
	if n := len(pendingRows(t, h.s)); n != maxPendingApprovals {
		t.Errorf("%d previews wait, want %d", n, maxPendingApprovals)
	}
	h.answer = choose("Send")
	h.call(t, &mcp.CallToolParams{})
	if h.acted != 1 {
		t.Error("previews blocked another ask")
	}
	if _, err := h.s.begin(ctx, beginInput{ids[0]}); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("the oldest preview: %v", err)
	}
	approveTestPlan(t, h.s, ids[24])
	if _, err := h.s.begin(ctx, beginInput{ids[24]}); err != nil {
		t.Errorf("the newest preview: %v", err)
	}
}

func TestPrepareRefusesHiddenCharactersInLetters(t *testing.T) {
	s := testService(t)
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for text, ok := range map[string]bool{"Dear {{.BrokerName}}\u200b": false, "Dear {{.BrokerName}}\U000e0041": false, "Dear {{.BrokerName}}\r\nBye": true} {
		cfg.Options.Template, cfg.Options.CustomTemplate = "custom", text
		if err := config.Save(s.opts.ConfigPath, cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := s.prepare(context.Background(), prepareInput{BrokerIDs: []string{"one"}}); (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// An area's argument called action or outcome must not get browser_action's values.
func TestEnumsBelongToTheirTool(t *testing.T) {
	type in struct {
		Action  string `json:"action"`
		Outcome string `json:"outcome"`
	}
	sc := inputSchema[in]("some_tool")
	if len(sc.Properties["action"].Enum)+len(sc.Properties["outcome"].Enum) != 0 {
		t.Error("another tool's allowed values were added")
	}
	if len(inputSchema[actionInput]("browser_action").Properties["action"].Enum) != 2 {
		t.Error("browser_action lost its own")
	}
}
