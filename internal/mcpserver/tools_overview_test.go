// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// overviewSamples are the sample arguments TestInputSchemasAcceptSamples checks.
var overviewSamples = toolSamples{
	good: map[string][]m{
		"get_overview": {{}, {"group": "waiting", "offset": 100}},
		"get_progress": {{}},
		"open_page":    {{"page": "mail"}, {"page": "approvals"}, {"page": "unlock"}, {"page": "letters"}, {"page": "replies"}, {"page": "settings"}},
	},
	bad: map[string][]m{
		"get_overview": {{"group": "everyone"}},
		"open_page":    {{}, {"page": ""}, {"page": "https://other.example"}, {"page": "/reset"}, {"page": "Mail"}},
	},
}

// callOverview runs fn and returns its result as the client reads it.
func callOverview[O, I any](t *testing.T, tool string, in I, fn func(context.Context, I) (map[string]any, error)) O {
	t.Helper()
	out, err := fn(context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	_ = json.Unmarshal(raw, &v)
	schema, err := outputSchema(tool, outputTypes[tool]).Resolve(&jsonschema.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(v); err != nil {
		t.Errorf("%s result %s does not match its output schema: %v", tool, raw, err)
	}
	if strings.Contains(string(raw), "SECRET-DO-NOT-RETURN") {
		t.Errorf("%s returned a password: %s", tool, raw)
	}
	var typed O
	if err := json.Unmarshal(raw, &typed); err != nil {
		t.Fatal(err)
	}
	return typed
}

func TestOverviewAndProgressWorkBeforeSetup(t *testing.T) {
	s := testService(t)
	if err := os.Remove(s.opts.ConfigPath); err != nil {
		t.Fatal(err)
	}
	o := callOverview[overviewOut](t, "get_overview", overviewInput{}, s.overview)
	pages := map[string]string{}
	for _, step := range o.Setup {
		pages[step.ID] = step.Page
	}
	if o.ReadyToSend || len(o.Groups) != 0 || len(pages) != 3 || pages["profile"] != "" || pages["mail"] != "mail" || pages["mailbox"] != "settings" {
		t.Errorf("before setup: %+v", o)
	}
	if len(o.Next) != 3 || !strings.Contains(o.Next[0], "in the chat") || !strings.Contains(o.Next[1], `"mail"`) {
		t.Errorf("next: %q", o.Next)
	}
	if g := callOverview[progressOut](t, "get_progress", emptyInput{}, s.progress); g.Running || g.Total != 0 || !strings.Contains(g.Note, "not set up") {
		t.Errorf("progress before setup: %+v", g)
	}
}

func TestOverviewPagesThroughTheSameGroups(t *testing.T) {
	s := testService(t)
	livesIn(t, s, "US")
	db := &broker.BrokerDatabase{}
	for i := range 130 {
		db.Brokers = append(db.Brokers, broker.Broker{ID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("Company %03d", i), Email: "privacy@c.example", Region: "eu"})
	}
	s.opts.BrokerPath = t.TempDir() + "/brokers.yaml"
	if err := db.Save(s.opts.BrokerPath); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Add(&history.Record{ProfileID: "alice", BrokerID: "c5", BrokerName: "Company 005", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	e, p, err := s.env()
	if err != nil {
		t.Fatal(err)
	}
	want, err := e.Overview(p, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	first := callOverview[overviewOut](t, "get_overview", overviewInput{}, s.overview)
	if !first.Untrusted || first.ProfileID != "alice" || len(first.Groups) != 4 {
		t.Fatalf("overview: %+v", first)
	}
	for i, g := range first.Groups {
		var got []string
		for offset := 0; ; {
			page := callOverview[overviewOut](t, "get_overview", overviewInput{Group: g.ID, Offset: offset}, s.overview)
			if len(page.Groups) != 1 || page.Groups[0].Total != g.Total {
				t.Fatalf("only %s: %+v", g.ID, page.Groups)
			}
			for _, c := range page.Groups[0].Companies {
				got = append(got, c.ID+" "+c.Note)
			}
			if offset = page.Groups[0].NextOffset; offset == 0 {
				break
			}
		}
		var all []string
		for _, c := range want.Groups[i].Companies {
			all = append(all, c.ID+" "+c.Note)
		}
		if g.ID != want.Groups[i].ID || g.Title != want.Groups[i].Title || !slices.Equal(got, all) {
			t.Errorf("%s: got %d companies, want %d", g.ID, len(got), len(all))
		}
		if g.ID == actions.GroupNew && (len(g.Companies) != overviewRest || g.NextOffset != overviewRest || g.Total != 129) {
			t.Errorf("uncut: %d of %d, next %d", len(g.Companies), g.Total, g.NextOffset)
		}
	}
}

func livesIn(t *testing.T, s *Service, country string) {
	t.Helper()
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range cfg.Profiles {
		cfg.Profiles[i].Country = country
	}
	if err := config.Save(s.opts.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
}

// Outside the United States the home page sorts otherwise, and so does this.
func TestOverviewElsewhereHasTheHomePagesGroups(t *testing.T) {
	s := testService(t)
	livesIn(t, s, "NO")
	for _, id := range []string{"one", "two"} {
		if err := s.store.Add(&history.Record{ProfileID: "alice", BrokerID: id, BrokerName: id, Template: "gdpr", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.AddBrokerResponse(&history.BrokerResponse{ProfileID: "alice", BrokerID: "two", BrokerName: "two", ResponseType: "unknown", NeedsReview: true, ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	o := callOverview[overviewOut](t, "get_overview", overviewInput{}, s.overview)
	var got []string
	for _, g := range o.Groups {
		got = append(got, fmt.Sprint(g.ID, " ", g.Total))
	}
	if want := []string{"awaiting_response 0", "confirmed 0", "rejected 0", "no_data_held 0", "action_needed 1"}; !slices.Equal(got, want) {
		t.Errorf("groups %q, want %q", got, want)
	}
	if next := strings.Join(o.Next, " "); !strings.Contains(next, "need the user: 1") || !strings.Contains(next, "written to so far: 2") {
		t.Errorf("next: %q", o.Next)
	}
	if o = callOverview[overviewOut](t, "get_overview", overviewInput{Group: actions.LedgerAction}, s.overview); len(o.Groups) != 1 || o.Groups[0].Companies[0].ID != "two" {
		t.Errorf("one group: %+v", o.Groups)
	}
}

func TestOverviewCountsOnlyQuestionsTheUserWasAsked(t *testing.T) {
	s := testService(t)
	waiting := func() int {
		t.Helper()
		return callOverview[overviewOut](t, "get_overview", overviewInput{}, s.overview).ApprovalsWaiting
	}
	preview, err := s.prepare(context.Background(), prepareInput{BrokerIDs: []string{"one"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := waiting(); n != 0 {
		t.Errorf("a preview counts as %d questions", n)
	}
	s.opts.OpenPage = func(string) (string, bool, error) { return "http://127.0.0.1:1/automation", true, nil }
	if _, err := s.begin(context.Background(), beginInput{BatchID: preview["batch_id"].(string)}); err == nil {
		t.Fatal("began without a yes")
	}
	if n := waiting(); n != 1 {
		t.Errorf("waiting = %d, want 1", n)
	}
}

func TestProgressComesFromTheHistory(t *testing.T) {
	s := testService(t)
	if g := callOverview[progressOut](t, "get_progress", emptyInput{}, s.progress); g.ApprovedAt != "" || !strings.Contains(g.Note, "No send") {
		t.Errorf("nothing approved: %+v", g)
	}
	if err := s.store.CreateBatchApproval(history.BatchApproval{PlanID: "plan", ProfileID: "alice", Digest: "d", Preview: `{"ask":{"kind":"letters","count":2,"companies":["One","Two"]}}`, ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	approveAllPending(t, s)
	if err := s.store.ConsumeBatchApproval("alice", "plan", "d"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Add(&history.Record{ProfileID: "alice", BrokerID: "one", BrokerName: "One", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	again, err := New(s.opts) // Claude was restarted
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	g := callOverview[progressOut](t, "get_progress", emptyInput{}, again.progress)
	if g.Running || g.ApprovedAt == "" || g.Total != 2 || g.Sent != 1 || g.Left != 1 || g.DailyLimit != 1 || !strings.Contains(g.Note, "daily limit") {
		t.Errorf("after a restart: %+v", g)
	}
}

func TestOpenPage(t *testing.T) {
	s := testService(t)
	if _, err := s.openPage(context.Background(), pageInput{Page: "mail"}); err == nil || !strings.Contains(err.Error(), "open Outis") {
		t.Errorf("with no way to open one: %v", err)
	}
	var asked []string
	opened, fail := true, error(nil)
	s.ConnectPages(func(configPath, _ string) func(string) (string, bool, error) {
		if configPath != s.opts.ConfigPath {
			t.Errorf("connected to %q", configPath)
		}
		return func(page string) (string, bool, error) {
			asked = append(asked, page)
			return "http://127.0.0.1:1/" + page, opened, fail
		}
	})
	got := callOverview[openPageOut](t, "open_page", pageInput{Page: "mail"}, s.openPage)
	if !got.Opened || got.URL != "http://127.0.0.1:1/mail" || !strings.Contains(got.Note, "Several people") {
		t.Errorf("opened: %+v", got)
	}
	opened = false
	if got = callOverview[openPageOut](t, "open_page", pageInput{Page: "settings"}, s.openPage); got.Opened || !strings.Contains(got.Note, "link") {
		t.Errorf("no browser: %+v", got)
	}
	if got = callOverview[openPageOut](t, "open_page", pageInput{Page: "unlock"}, s.openPage); got.URL != "" || len(asked) != 2 {
		t.Errorf("no passphrase is set, but: %+v, %v", got, asked)
	}
	fail = errors.New("no port")
	if _, err := s.openPage(context.Background(), pageInput{Page: "mail"}); !errors.Is(err, fail) {
		t.Errorf("err = %v", err)
	}
	fail = nil
	for range maxPrompts {
		_, _ = s.openPage(context.Background(), pageInput{Page: "mail"})
	}
	if len(asked) != maxPrompts {
		t.Errorf("%d pages opened in a row, want at most %d", len(asked), maxPrompts)
	}
}

func TestLockedOverviewPointsToTheUnlockPage(t *testing.T) {
	s := testService(t)
	t.Cleanup(func() { config.SetPassphrase("") })
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetPassphraseProtection("correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(s.opts.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	config.SetPassphrase("")
	o := callOverview[overviewOut](t, "get_overview", overviewInput{}, s.overview)
	if o.ReadyToSend || len(o.Setup) == 0 || o.Setup[0].ID != "unlock" || o.Setup[0].Page != "unlock" {
		t.Errorf("locked: %+v", o.Setup)
	}
	s.opts.OpenPage = func(page string) (string, bool, error) { return "http://127.0.0.1:1/" + page, true, nil }
	if got := callOverview[openPageOut](t, "open_page", pageInput{Page: "unlock"}, s.openPage); !got.Opened {
		t.Errorf("unlock page: %+v", got)
	}
}

func TestProgressNotes(t *testing.T) {
	e := &actions.Env{Cfg: &config.Config{}}
	now := time.Now()
	for _, tc := range []struct {
		g         actions.Progress
		want, not string
	}{
		{actions.Progress{Approved: now, Total: 2, Left: 2, Starting: true, DailyLimit: 9}, "starting", "new yes"},
		{actions.Progress{Approved: now, Total: 2, Left: 2, DailyLimit: 9}, "new yes", "starting"},
		{actions.Progress{Approved: now, Total: 2, Left: 1, Sent: 1, DailyLimit: 9, Batch: true}, "send_email", "stopped"},
		{actions.Progress{Approved: now, Total: 2, Left: 1, Sent: 1, DailyLimit: 1, Batch: true, SentDay: 1}, "daily limit", "starting"},
	} {
		if got := progressNote(e, tc.g); !strings.Contains(got, tc.want) || strings.Contains(got, tc.not) {
			t.Errorf("%+v: %q", tc.g, got)
		}
	}
}

// send_email's letters are an approved send too.
func TestProgressCountsABatchsLetters(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	if g := callOverview[progressOut](t, "get_progress", emptyInput{}, s.progress); g.Total != 1 || g.Left != 1 || g.Starting {
		t.Errorf("before sending: %+v", g)
	}
	if _, err := s.send(context.Background(), sendInput{id, "one"}); err != nil {
		t.Fatal(err)
	}
	if g := callOverview[progressOut](t, "get_progress", emptyInput{}, s.progress); g.Total != 1 || g.Sent != 1 || g.Left != 0 {
		t.Errorf("after sending: %+v", g)
	}
}
