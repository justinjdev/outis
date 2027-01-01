// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/history"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const newProtocol, oldProtocol = "2026-07-28", "2025-06-18"

type askIn struct {
	Word string `json:"word,omitempty"`
}
type askOut struct {
	Did string `json:"did"`
}

type answerFunc func() (*mcp.ElicitResult, error)

// askTool is a made-up tool behind the approval path. The question and the
// person's answer can be changed between and during calls.
type askTool struct {
	s       *Service
	cs      *mcp.ClientSession
	ask     ask
	acted   int
	boxes   int
	message string
	answer  answerFunc
	planErr error
}

func choose(word string) answerFunc {
	return func() (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{boxField: word}}, nil
	}
}

func respond(action string) answerFunc {
	return func() (*mcp.ElicitResult, error) { return &mcp.ElicitResult{Action: action}, nil }
}

func testAsk() ask {
	return ask{Kind: "reply", Title: "Outis: send this reply?", To: "privacy@one.example", From: "alice@example.com", Companies: []string{"One"}, Text: "Please delete my data.", State: "s1"}
}

// byHand is a client that returns the question instead of showing it.
func byHand() mcp.ClientOptions {
	return mcp.ClientOptions{MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true}}
}

func newAskTool(t *testing.T, protocol string, opts mcp.ClientOptions) *askTool {
	t.Helper()
	h := &askTool{s: testService(t), ask: testAsk(), answer: respond("cancel")}
	for _, name := range []string{"test_ask", "test_other"} {
		outputTypes[name] = askOut{}
		t.Cleanup(func() { delete(outputTypes, name) })
		registerAsk(h.s, name, "test", false, func(context.Context, askIn) (ask, func(context.Context) (map[string]any, error), error) {
			return h.ask, func(context.Context) (map[string]any, error) {
				h.acted++
				return map[string]any{"did": "it"}, nil
			}, h.planErr
		})
	}
	if opts.Capabilities == nil {
		opts.ElicitationHandler = func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			h.boxes++
			h.message = r.Params.Message
			return h.answer()
		}
	}
	h.cs = connect(t, h.s, protocol, &opts)
	return h
}

func connect(t *testing.T, s *Service, protocol string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	a, b := mcp.NewInMemoryTransports()
	ss, err := s.MCP.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, opts).Connect(ctx, b, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func (h *askTool) call(t *testing.T, params *mcp.CallToolParams) map[string]any {
	t.Helper()
	if params.Name == "" {
		params.Name = "test_ask"
	}
	r, err := h.cs.CallTool(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	for _, row := range pendingRows(t, h.s) {
		if strings.Contains(string(raw), row.PlanID) {
			t.Errorf("the result names the stored row: %s", raw)
		}
	}
	if r.IsError {
		t.Fatalf("error result: %s", raw)
	}
	out, _ := r.StructuredContent.(map[string]any)
	return out
}

func (h *askTool) want(t *testing.T, what string, acted, pending int) {
	t.Helper()
	if got := len(pendingRows(t, h.s)); h.acted != acted || got != pending {
		t.Fatalf("%s: acted %d times with %d waiting, want %d and %d", what, h.acted, got, acted, pending)
	}
}

func bothProtocols(t *testing.T, fn func(t *testing.T, protocol string)) {
	for _, p := range []string{newProtocol, oldProtocol} {
		t.Run(p, func(t *testing.T) { fn(t, p) })
	}
}

func TestBoxAnswers(t *testing.T) {
	bothProtocols(t, func(t *testing.T, protocol string) {
		h := newAskTool(t, protocol, mcp.ClientOptions{})
		if h.answer = choose("Send"); h.call(t, &mcp.CallToolParams{})["did"] != "it" {
			t.Fatal("a yes did not act")
		}
		h.want(t, "yes", 1, 0)
		if h.boxes != 1 || !strings.Contains(h.message, "Please delete my data.") {
			t.Fatalf("%d boxes, message %q", h.boxes, h.message)
		}
		h.answer = choose("Don't send")
		if out := h.call(t, &mcp.CallToolParams{}); out["declined"] != true {
			t.Fatalf("no: %v", out)
		}
		h.want(t, "no", 1, 0)
		if h.boxes != 2 {
			t.Fatal("the second use did not ask again")
		}
		h.forget(t)
		h.answer = respond("decline")
		h.call(t, &mcp.CallToolParams{})
		h.want(t, "decline", 1, 0)
		h.forget(t)
		h.answer = respond("cancel")
		for range 2 {
			if out := h.call(t, &mcp.CallToolParams{}); out["waiting"] != true || out["where"] != "page" {
				t.Fatalf("closed: %v", out)
			}
			h.want(t, "closed", 1, 1)
		}
		approveAllPending(t, h.s)
		h.call(t, &mcp.CallToolParams{})
		h.want(t, "approved on the page after closing", 2, 0)
	})
}

func TestBoxYesIsRecordedWithTheClient(t *testing.T) {
	bothProtocols(t, func(t *testing.T, protocol string) {
		h := newAskTool(t, protocol, mcp.ClientOptions{})
		h.answer = choose("Send")
		h.call(t, &mcp.CallToolParams{})
		var by string
		if err := testDB(t, h.s).QueryRow(`SELECT approved_by FROM batch_approvals`).Scan(&by); err != nil || by != "box:test" {
			t.Fatalf("approved_by = %q, %v", by, err)
		}
	})
}

// forget makes earlier answers and boxes long ago.
func (h *askTool) forget(t *testing.T) {
	t.Helper()
	h.s.prompts = nil
	if _, err := testDB(t, h.s).Exec(`UPDATE batch_approvals SET consumed_at = ? WHERE consumed_at IS NOT NULL`, time.Now().UTC().Add(-askRest-time.Second)); err != nil {
		t.Fatal(err)
	}
}

// open makes a first call and returns the state of the box it asks for.
func (h *askTool) open(t *testing.T) string {
	t.Helper()
	r, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "test_ask"})
	if err != nil || len(r.InputRequests) != 1 || r.RequestState == "" || len(r.Content) != 0 {
		t.Fatalf("no box: %+v %v", r, err)
	}
	return r.RequestState
}

func answerWith(state string, res *mcp.ElicitResult) *mcp.CallToolParams {
	return &mcp.CallToolParams{RequestState: state, InputResponses: mcp.InputResponseMap{boxKey: res}}
}

func yes() *mcp.ElicitResult {
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{boxField: "Send"}}
}

// The newer protocol hands an answer to the server unchecked.
func TestUnknownAnswerIsANo(t *testing.T) {
	answers := []*mcp.ElicitResult{{Action: "sure", Content: map[string]any{boxField: "Send"}}}
	for _, content := range []map[string]any{nil, {}, {boxField: "maybe"}, {boxField: "send"}, {boxField: true}, {boxField: []any{"Send"}}, {"other": "Send"}} {
		answers = append(answers, &mcp.ElicitResult{Action: "accept", Content: content})
	}
	h := newAskTool(t, newProtocol, byHand())
	for _, a := range answers {
		if out := h.call(t, answerWith(h.open(t), a)); out["declined"] != true {
			t.Errorf("%+v: %v", a, out)
		}
		h.want(t, fmt.Sprintf("%+v", a), 0, 0)
		h.forget(t)
	}
}

func TestForgedAnswersDoNothing(t *testing.T) {
	h := newAskTool(t, newProtocol, byHand())
	h.call(t, answerWith("", yes()))
	h.want(t, "answer on a first call", 0, 0)
	// a row that waits on the page, with no box for it
	want, err := askDigest("alice", "test_ask", askIn{}, h.ask)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.pendingRow("alice", want, h.ask); err != nil {
		t.Fatal(err)
	}
	row := pendingRows(t, h.s)[0]
	for _, state := range []string{"", "guess", row.PlanID, row.Digest} {
		if out := h.call(t, answerWith(state, yes())); out["waiting"] != true {
			t.Errorf("state %q: %v", state, out)
		}
		h.want(t, "forged state "+state, 0, 1)
	}
	// an answer with its real state but for another tool
	p := answerWith(h.open(t), yes())
	p.Name = "test_other"
	h.call(t, p)
	h.want(t, "answer given to another tool", 0, 0)
}

// An older client can put the same fields in its first call.
func TestForgedAnswerOnOlderProtocol(t *testing.T) {
	h := newAskTool(t, oldProtocol, mcp.ClientOptions{})
	h.call(t, answerWith("guess", yes()))
	h.want(t, "answer on a first call", 0, 0)
	if h.boxes != 0 {
		t.Error("a forged answer opened a box")
	}
}

func TestAnswerCountsOnce(t *testing.T) {
	h := newAskTool(t, newProtocol, byHand())
	first, second := h.open(t), h.open(t)
	h.want(t, "two boxes for one question", 0, 1)
	h.call(t, answerWith(first, yes()))
	h.call(t, answerWith(first, yes()))
	h.call(t, answerWith(second, yes()))
	h.want(t, "one yes", 1, 0)

	// a no in the box beats an approval on the page that was not used yet
	state := h.open(t)
	approveAllPending(t, h.s)
	h.call(t, answerWith(state, &mcp.ElicitResult{Action: "decline"}))
	h.forget(t)
	h.open(t)
	h.want(t, "no after an unused page approval", 1, 1)

	// a closed box can't be answered later
	state = h.open(t)
	h.call(t, answerWith(state, &mcp.ElicitResult{Action: "cancel"}))
	h.call(t, answerWith(state, yes()))
	h.want(t, "yes after closing", 1, 1)
}

// A failed box or an answer the SDK refuses never reaches the tool again.
func TestBoxErrorStaysHarmless(t *testing.T) {
	for name, answer := range map[string]answerFunc{
		"error":        func() (*mcp.ElicitResult, error) { return nil, fmt.Errorf("window gone") },
		"wrong answer": choose("maybe"),
	} {
		h := newAskTool(t, oldProtocol, mcp.ClientOptions{})
		h.answer = answer
		if r, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "test_ask"}); err == nil && !r.IsError {
			t.Errorf("%s: %+v", name, r)
		}
		h.want(t, name, 0, 1)
		h.answer = choose("Send")
		h.call(t, &mcp.CallToolParams{})
		h.want(t, name+", then a yes", 1, 0)
	}
}

func TestClientsWithoutFormsUseThePage(t *testing.T) {
	url := &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}
	for name, caps := range map[string]*mcp.ClientCapabilities{"none": {}, "url only": {Elicitation: url}} {
		bothProtocols(t, func(t *testing.T, protocol string) {
			h := newAskTool(t, protocol, mcp.ClientOptions{Capabilities: caps})
			if out := h.call(t, &mcp.CallToolParams{}); out["where"] != "page" || out["waiting"] != true {
				t.Fatalf("%s: %v", name, out)
			}
			h.want(t, name, 0, 1)
			approveAllPending(t, h.s)
			h.call(t, &mcp.CallToolParams{})
			h.want(t, name+" approved", 1, 0)
			h.call(t, &mcp.CallToolParams{})
			h.want(t, name+" second use", 1, 1)
		})
	}
	for _, c := range []struct {
		caps *mcp.ClientCapabilities
		want bool
	}{
		{nil, false}, {&mcp.ClientCapabilities{}, false}, {&mcp.ClientCapabilities{Elicitation: url}, false},
		{&mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{}}, true},
		{&mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}}, true},
	} {
		if canShowBox(c.caps) != c.want {
			t.Errorf("canShowBox(%+v) = %v", c.caps, !c.want)
		}
	}
}

func testDB(t *testing.T, s *Service) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", history.DBPathFor(s.opts.ConfigPath))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestApprovalEndsAfterFifteenMinutes(t *testing.T) {
	if approvalTTL != 15*time.Minute {
		t.Fatal("an approval must last 15 minutes")
	}
	bothProtocols(t, func(t *testing.T, protocol string) {
		h := newAskTool(t, protocol, mcp.ClientOptions{})
		db := testDB(t, h.s)
		secondLate := func() {
			if _, err := db.Exec(`UPDATE batch_approvals SET expires_at = ? WHERE consumed_at IS NULL`, time.Now().UTC().Add(-time.Second)); err != nil {
				t.Error(err)
			}
		}
		h.answer = func() (*mcp.ElicitResult, error) { secondLate(); return yes(), nil }
		if out := h.call(t, &mcp.CallToolParams{}); out["waiting"] != true {
			t.Fatalf("late yes: %v", out)
		}
		h.want(t, "late yes in the box", 0, 0)
		h.answer = respond("cancel")
		h.call(t, &mcp.CallToolParams{})
		approveAllPending(t, h.s)
		secondLate()
		h.call(t, &mcp.CallToolParams{})
		h.want(t, "late use of a page approval", 0, 1)
	})
	s := testService(t)
	if _, ok := s.takeBox(s.openBox(openBox{expires: time.Now().Add(-time.Second)})); ok {
		t.Error("an expired box still takes an answer")
	}
}

// askVariants changes each field of an ask in turn, so a new field is covered too.
func askVariants() map[string]ask {
	out := map[string]ask{}
	typ := reflect.TypeFor[ask]()
	for i := range typ.NumField() {
		a := testAsk()
		switch name := typ.Field(i).Name; name {
		case "Kind":
			a.Kind = "file"
		case "Companies", "Details", "Notes":
			reflect.ValueOf(&a).Elem().Field(i).Set(reflect.ValueOf([]string{"new"}))
		case "Count":
			a.Count = 7
		case "Changes":
			a.Changes = []change{{"limit", "1", "2"}}
		case "page":
			a.page = map[string]any{"emails": "other"}
		default:
			f := reflect.ValueOf(&a).Elem().Field(i)
			f.SetString(f.String() + "!")
		}
		out[typ.Field(i).Name] = a
	}
	hidden := testAsk()
	hidden.To += "\u200b" // looks the same, so only the raw value tells them apart
	out["hidden character in To"] = hidden
	return out
}

func TestAnyChangedFieldAsksAgain(t *testing.T) {
	for name, changed := range askVariants() {
		h := newAskTool(t, newProtocol, mcp.ClientOptions{})
		h.answer = func() (*mcp.ElicitResult, error) { h.ask = changed; return yes(), nil }
		if out := h.call(t, &mcp.CallToolParams{}); out["waiting"] != true || h.boxes != 1 {
			t.Errorf("%s changed under the box: %v after %d boxes", name, out, h.boxes)
		}
		h.want(t, name+" changed under the box", 0, 0)

		h.ask, h.answer = testAsk(), respond("cancel")
		h.call(t, &mcp.CallToolParams{})
		approveAllPending(t, h.s)
		h.ask = changed
		h.call(t, &mcp.CallToolParams{})
		h.want(t, name+" changed after approval", 0, 1)
	}
}

func TestApprovalIsBoundToToolArgumentsAndProfile(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	h.call(t, &mcp.CallToolParams{})
	approveAllPending(t, h.s)
	h.call(t, &mcp.CallToolParams{Name: "test_other"})
	h.want(t, "another tool", 0, 1)
	h.call(t, &mcp.CallToolParams{Arguments: map[string]any{"word": "x"}})
	h.want(t, "other arguments", 0, 2)
	h.s.opts.ProfileID = "bob"
	h.call(t, &mcp.CallToolParams{})
	h.want(t, "another profile", 0, 3)
	h.s.opts.ProfileID = "alice"
	h.call(t, &mcp.CallToolParams{})
	h.want(t, "the approved call", 1, 3)
}

func TestPendingApprovalsAreCapped(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	for i := range maxPendingApprovals {
		h.call(t, &mcp.CallToolParams{Arguments: map[string]any{"word": fmt.Sprint(i)}})
	}
	h.want(t, "full", 0, maxPendingApprovals)
	r, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "test_ask"})
	if err != nil || !r.IsError {
		t.Fatalf("over the cap: %+v %v", r, err)
	}
	h.call(t, &mcp.CallToolParams{Arguments: map[string]any{"word": "3"}})
	h.want(t, "a waiting one is reused", 0, maxPendingApprovals)
	h.s.opts.ProfileID = "bob"
	h.call(t, &mcp.CallToolParams{})
	h.want(t, "the cap is per profile", 0, maxPendingApprovals+1)
}

func TestAskWorksBeforeSetup(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	if err := os.Remove(h.s.opts.ConfigPath); err != nil {
		t.Fatal(err)
	}
	h.s.opts.ProfileID = ""
	h.answer = choose("Send")
	h.call(t, &mcp.CallToolParams{})
	h.want(t, "no config", 1, 0)
	if err := os.WriteFile(h.s.opts.ConfigPath, []byte("profiles: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.askProfile(); err == nil {
		t.Error("a broken config counts as none")
	}
}

func (h *askTool) refused(t *testing.T, a ask) {
	t.Helper()
	h.ask = a
	r, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "test_ask"})
	if err != nil || !r.IsError {
		t.Errorf("%+v: %+v %v", a, r, err)
	}
}

func TestUnexplainedAskIsRefused(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	untitled, unknown, none := testAsk(), testAsk(), testAsk()
	untitled.Title, unknown.Kind, none.Kind = "", "wire", ""
	for _, a := range []ask{untitled, unknown, none} {
		h.refused(t, a)
	}
	h.want(t, "unexplained", 0, 0)
}

// What the person reads must be what is sent, so hidden characters in the
// text are refused and not cleaned up.
func TestHiddenCharactersInTextAreRefused(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	h.answer = choose("Send")
	for _, c := range []string{"\U000e0041", "\u200b", "\u200d", "\u2060", "\ufeff", "\u202e", "\u2066", "\u00ad", "\ufe0f", "\U000e0100", "\u3164", "\u2800", "\ue000", "\x00", "\x1b", "\r", "\u0085", "\u2028"} {
		a := testAsk()
		a.Text += c
		h.refused(t, a)
		a = testAsk()
		a.Changes = []change{{"letter", "old", "new" + c}}
		h.refused(t, a)
	}
	a := testAsk()
	a.page = map[string]any{"profile_fields": map[string]string{"phone": "555\u200b"}} // what the Automation page would refuse
	h.refused(t, a)
	a = testAsk()
	a.From = "a\xff@b.example" // another invalid byte would give the same digest
	h.refused(t, a)
	h.want(t, "hidden characters", 0, 0)
	if h.boxes != 0 {
		t.Errorf("%d boxes", h.boxes)
	}
	for _, text := range []string{"Gr\u00fc\u00dfe, \u5b57 e\u0301 \u00a0\U0001f600", "one\n\ttwo"} {
		h.ask = testAsk()
		h.ask.Text = text
		h.call(t, &mcp.CallToolParams{})
		approveAllPending(t, h.s)
	}
	if h.boxes != 1 {
		t.Errorf("ordinary text: %d boxes, want 1", h.boxes)
	}
}

func TestWhatDoesNotFitGoesToThePageWhole(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	h.answer = choose("Send")
	for _, text := range []string{strings.Repeat("x", 3001), strings.Repeat("word ", 60) + "end", "two\n\tlines"} {
		h.ask.Text = text
		if out := h.call(t, &mcp.CallToolParams{}); out["where"] != "page" {
			t.Fatalf("%d characters: %v", len(text), out)
		}
		rows := pendingRows(t, h.s)
		var p struct{ Ask ask }
		if err := json.Unmarshal([]byte(rows[len(rows)-1].Preview), &p); err != nil || p.Ask.Text != text {
			t.Fatalf("the page does not get the whole text: %v", err)
		}
	}
	if h.boxes != 0 || h.acted != 0 {
		t.Fatalf("%d boxes, %d acts", h.boxes, h.acted)
	}
}

func TestOpenPageOnceWhenItGoesToThePage(t *testing.T) {
	h := newAskTool(t, newProtocol, mcp.ClientOptions{})
	var pages []string
	h.s.opts.OpenPage = func(page string) (string, bool, error) {
		pages = append(pages, page)
		return "http://127.0.0.1:1/automation", true, nil
	}
	for range 2 {
		out := h.call(t, &mcp.CallToolParams{})
		if out["url"] != "http://127.0.0.1:1/automation" || !strings.Contains(fmt.Sprint(out["note"]), "http://127.0.0.1:1/automation") {
			t.Fatalf("no link for the user: %v", out)
		}
	}
	if len(pages) != 1 || pages[0] != "approvals" {
		t.Errorf("opened %v, want the approvals page once", pages)
	}
	h.answer = choose("Send")
	h.call(t, &mcp.CallToolParams{})
	h.answer = choose("Don't send")
	h.call(t, &mcp.CallToolParams{})
	if len(pages) != 1 {
		t.Error("an answer in the box opened the page")
	}
	h.forget(t)
	h.s.opts.OpenPage = func(string) (string, bool, error) { return "", false, fmt.Errorf("no browser") }
	h.answer = respond("cancel")
	if out := h.call(t, &mcp.CallToolParams{}); out["where"] != "page" || out["url"] != nil {
		t.Errorf("page that can't be opened: %v", out)
	}
}

func TestBeginAndRetryUseTheBox(t *testing.T) {
	bothProtocols(t, func(t *testing.T, protocol string) {
		s := testService(t)
		answer, boxes := respond("cancel"), 0
		cs := connect(t, s, protocol, &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			boxes++
			return answer()
		}})
		call := func(name string, args map[string]any, a answerFunc) *mcp.CallToolResult {
			t.Helper()
			answer = a
			r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		preview, err := s.prepare(context.Background(), prepareInput{BrokerIDs: []string{"one"}})
		if err != nil {
			t.Fatal(err)
		}
		id := preview["batch_id"].(string)
		begin := map[string]any{"batch_id": id}
		if r := call("begin_batch", begin, respond("cancel")); !r.IsError || s.active != nil || boxes != 1 {
			t.Fatalf("closed box: %+v after %d boxes", r, boxes)
		}
		if r := call("begin_batch", begin, choose("Don't allow")); !r.IsError || s.active != nil || len(pendingRows(t, s)) != 0 {
			t.Fatalf("refused box: %+v", r)
		}
		(&askTool{s: s}).forget(t)
		if r := call("begin_batch", begin, choose("Allow")); r.IsError || s.active == nil {
			t.Fatalf("allowed box: %+v", r)
		}
		if err := s.store.ClaimAutomationAction("alice", "k", "send:one"); err != nil {
			t.Fatal(err)
		}
		retry := map[string]any{"batch_id": id, "broker_id": "one", "action_key": "k", "reason": "You looked and it is not there."}
		if r := call("retry_action", retry, choose("Don't allow")); !r.IsError || boxes != 4 {
			t.Fatalf("refused retry: %+v after %d boxes", r, boxes)
		}
		(&askTool{s: s}).forget(t)
		if r := call("retry_action", retry, choose("Allow")); r.IsError {
			t.Fatalf("allowed retry: %+v", r)
		}
	})
}

var updatePreviews = flag.Bool("update-previews", false, "rewrite testdata/approval_previews.json")

// internal/web reads the same file to check that its page shows every kind in
// full, so a field added here and not there fails that test.
func TestApprovalPreviewsGolden(t *testing.T) {
	previews := map[string]json.RawMessage{}
	for kind := range history.AskKinds {
		preview, err := askPreview("alice", ask{
			Kind: kind, Title: "Title-" + kind, To: "to@one.example", From: "from@example.com", Count: 42, Companies: []string{"Company-A", "Company-B\u202e"}, Details: []string{"detail-phone"},
			Text: "Line-one\nLine-two", Changes: []change{{"change-name", "before-value", "after-value"}}, Notes: []string{"note-one"}, State: "SECRET-STATE",
		})
		if err != nil {
			t.Fatal(err)
		}
		previews[kind] = json.RawMessage(preview)
	}
	got, err := json.MarshalIndent(previews, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "approval_previews.json")
	if *updatePreviews {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("previews changed: run with -update-previews and check internal/web\n%s", got)
	}
	if strings.Contains(string(got), "SECRET-STATE") {
		t.Error("State is in the preview")
	}
}

func TestBoxYesWaitsForARunningSend(t *testing.T) {
	bothProtocols(t, func(t *testing.T, protocol string) {
		h := newAskTool(t, protocol, mcp.ClientOptions{})
		h.answer = func() (*mcp.ElicitResult, error) {
			h.planErr = actions.Refusal{Kind: actions.Busy, Text: "A send is running"} // it starts while the box is open
			return choose("Send")()
		}
		if r, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "test_ask", Arguments: askIn{}}); err == nil && !r.IsError {
			t.Fatalf("acted during a send: %+v", r)
		}
		h.want(t, "busy", 0, 0)
		h.planErr = nil
		if out := h.call(t, &mcp.CallToolParams{}); out["did"] != "it" || h.boxes != 1 {
			t.Errorf("the yes was lost: %v after %d boxes", out, h.boxes)
		}
		h.answer = respond("cancel")
		if out := h.call(t, &mcp.CallToolParams{}); out["waiting"] != true {
			t.Errorf("one yes counted twice: %v", out)
		}
	})
}
