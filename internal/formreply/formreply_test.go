// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package formreply

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/history"
)

type fakeSender struct {
	got []email.Message
	res email.Result
}

func (f *fakeSender) Send(_ context.Context, m email.Message) email.Result {
	f.got = append(f.got, m)
	if f.res.Error != nil {
		return f.res
	}
	return email.Result{Success: true, MessageID: "<sent@example.com>"}
}

type world struct {
	t      *testing.T
	cfg    *config.Config
	store  *history.Store
	list   []broker.Broker
	sender *fakeSender
	now    time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	cfg := &config.Config{
		Email:    config.EmailConfig{From: "jane@example.com", SMTP: config.SMTPConfig{Host: "smtp.example.com"}},
		Profiles: []config.NamedProfile{{ID: "default", Profile: config.Profile{FirstName: "Jane", LastName: "Sample", Address: "1 Main Street"}}},
	}
	cfg.Options.DailySendLimit = 450
	cfg.Options.RateLimitMs = 1
	cfg.Options.FormReplyApproved = Digest()
	return &world{t: t, cfg: cfg, store: s, sender: &fakeSender{}, now: time.Now()}
}

// refers has the company answer a letter of five days ago with "use our form".
func (w *world) refers(id string, change ...func(*history.BrokerResponse)) {
	w.t.Helper()
	w.list = append(w.list, broker.Broker{ID: id, Name: id + " Inc", Email: "privacy@" + id + ".example", Website: "https://" + id + ".example"})
	if err := w.store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Template: "tdpsa", Status: history.StatusSent, MessageID: "<letter-" + id + "@example.com>", SentAt: w.now.AddDate(0, 0, -5)}); err != nil {
		w.t.Fatal(err)
	}
	w.answers(id, change...)
	if err := w.store.OverridePipelineStatus("default", id, history.PipelineFormRequired); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) answers(id string, change ...func(*history.BrokerResponse)) {
	w.t.Helper()
	r := &history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, ResponseType: "form_required", FormURL: "https://" + id + ".example/optout",
		EmailFrom: "Help <help@" + id + ".example>", EmailSubject: "RE: Your request", MessageID: "<answer@" + id + ".example>", ReceivedAt: w.now.Add(-time.Hour)}
	for _, c := range change {
		c(r)
	}
	if err := w.store.AddBrokerResponse(r); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) run() ([]string, error) {
	w.t.Helper()
	return Run(context.Background(), w.cfg, w.store, w.cfg.Profiles[0], w.list, w.sender, w.now)
}

func (w *world) wantNone(why string) {
	w.t.Helper()
	if sent, _ := w.run(); len(sent) != 0 || len(w.sender.got) != 0 {
		w.t.Errorf("%s: replied anyway: %v", why, w.sender.got)
	}
}

func TestRepliesOnceInTheSameThread(t *testing.T) {
	w := newWorld(t)
	w.refers("acme")
	sent, err := w.run()
	if err != nil || len(sent) != 1 || sent[0] != "acme Inc" {
		t.Fatalf("sent %v, %v", sent, err)
	}
	m := w.sender.got[0]
	if m.To != "help@acme.example" || m.From != "jane@example.com" || m.Subject != "Re: Your request" {
		t.Errorf("message = %+v", m)
	}
	if m.InReplyTo != "<answer@acme.example>" || strings.Join(m.References, " ") != "<letter-acme@example.com> <answer@acme.example>" {
		t.Errorf("thread = %q %q", m.InReplyTo, m.References)
	}
	if !strings.Contains(m.Body, w.now.AddDate(0, 0, -5).Format("January 2, 2006")) || !strings.Contains(m.Body, "Jane Sample") {
		t.Errorf("body lacks the date or the name:\n%s", m.Body)
	}
	if strings.Contains(m.Body, "Main Street") || strings.Contains(m.Body, "{{") {
		t.Errorf("body says too much:\n%s", m.Body)
	}
	w.sender.got = nil
	w.wantNone("second run")
	w.answers("acme", func(r *history.BrokerResponse) {
		r.MessageID = "<again@acme.example>"
		r.ReceivedAt = w.now.Add(time.Hour)
	})
	w.wantNone("it insisted on the form")
}

func TestLeavesTheseAlone(t *testing.T) {
	reply := map[string]func(*history.BrokerResponse){
		"sender not verified":   func(r *history.BrokerResponse) { r.Unverified = true },
		"waiting for a person":  func(r *history.BrokerResponse) { r.NeedsReview = true },
		"another kind of reply": func(r *history.BrokerResponse) { r.ResponseType = "confirmation_required" },
		"months old":            func(r *history.BrokerResponse) { r.ReceivedAt = time.Now().AddDate(0, -3, 0) },
		"older than the letter": func(r *history.BrokerResponse) { r.ReceivedAt = time.Now().AddDate(0, 0, -6) },
	}
	for name, change := range reply {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.refers("acme", change)
			w.wantNone(name)
		})
	}
	settings := map[string]func(*world){
		"wording not approved":     func(w *world) { w.cfg.Options.FormReplyApproved = "" },
		"older wording approved":   func(w *world) { w.cfg.Options.FormReplyApproved = "0123" },
		"dry run":                  func(w *world) { w.cfg.Options.DryRun = true },
		"manual sending":           func(w *world) { w.cfg.Options.SendMode = "manual" },
		"no sending account":       func(w *world) { w.cfg.Email = config.EmailConfig{} },
		"company excluded":         func(w *world) { w.cfg.Options.ExcludedBrokers = []string{"acme"} },
		"daily limit used up":      func(w *world) { w.cfg.Options.DailySendLimit = 1; w.sentToday() },
		"no mailbox to write to":   func(w *world) { w.list[0].Email = "noreply@other.example"; w.list[0].Website = "https://other.example" },
		"company no longer listed": func(w *world) { w.list = nil },
		"person did the form":      func(w *world) { w.stage(history.PipelineFormFilled) },
		"already confirmed":        func(w *world) { w.stage(history.PipelineConfirmed) },
		"a newer answer": func(w *world) {
			w.answers("acme", func(r *history.BrokerResponse) {
				r.ResponseType = "pending"
				r.MessageID = "<p@x>"
				r.ReceivedAt = w.now
			})
		},
		"person is on it": func(w *world) {
			if err := w.store.AddPendingTask(&history.PendingTask{ProfileID: "default", BrokerID: "acme", BrokerName: "acme", TaskType: history.TaskManualForm, FormURL: "https://acme.example/optout", CreatedAt: w.now}); err != nil {
				w.t.Fatal(err)
			}
		},
	}
	for name, change := range settings {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.refers("acme")
			change(w)
			w.wantNone(name)
		})
	}
}

func (w *world) stage(p history.PipelineStatus) {
	w.t.Helper()
	if err := w.store.OverridePipelineStatus("default", "acme", p); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) sentToday() {
	w.t.Helper()
	if err := w.store.Add(&history.Record{ProfileID: "default", BrokerID: "other", BrokerName: "other", Status: history.StatusSent, SentAt: w.now.Add(-time.Hour)}); err != nil {
		w.t.Fatal(err)
	}
}

func TestDailyLimitCountsTheReplies(t *testing.T) {
	w := newWorld(t)
	w.cfg.Options.DailySendLimit = 2
	for _, id := range []string{"a1", "a2", "a3"} {
		w.refers(id)
	}
	if sent, err := w.run(); len(sent) != 2 || err != nil {
		t.Fatalf("sent %v, %v", sent, err)
	}
	if sent, _ := w.run(); len(sent) != 0 {
		t.Errorf("went past the limit: %v", sent)
	}
}

func TestFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		res   email.Result
		tries int
	}{
		"nothing left the machine": {email.Result{Error: errors.New("SMTP authentication failed")}, 2},
		"may have been delivered":  {email.Result{Uncertain: true, Error: errors.New("no reply")}, 1},
		"address refused":          {email.Result{Rejected: true, Error: errors.New("recipient rejected by server (550)")}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.refers("acme")
			w.sender.res = tc.res
			if sent, err := w.run(); len(sent) != 0 || err == nil {
				t.Fatalf("sent %v, %v", sent, err)
			}
			_, _ = w.run()
			if len(w.sender.got) != tc.tries {
				t.Errorf("tried %d times, want %d", len(w.sender.got), tc.tries)
			}
			if waiting, err := w.store.FormRepliesWaiting("default", w.now); err != nil || len(waiting) != 0 {
				t.Errorf("a failed reply counts as sent: %v %v", waiting, err)
			}
		})
	}
}

// A broken account must not be hammered once per company.
func TestStopsWhenSendingIsBroken(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"a1", "a2", "a3", "a4", "a5"} {
		w.refers(id)
	}
	w.sender.res = email.Result{Error: errors.New("SMTP authentication failed")}
	_, _ = w.run()
	if n := len(w.sender.got); n != maxFailures {
		t.Errorf("%d tries, want %d", n, maxFailures)
	}
}

func TestWordingClaimsNoLaw(t *testing.T) {
	for _, word := range []string{"law", "must", "§", "Act", "GDPR", "required"} {
		if strings.Contains(wording, word) {
			t.Errorf("the reply says %q, which is not true of every letter", word)
		}
	}
}
