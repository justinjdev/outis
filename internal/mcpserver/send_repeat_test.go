// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// A letter that certainly did not go out must not stand in the way of the next
// try, and while the passphrase is missing none is tried.
func TestSendEmailThatDidNotGoOutCanBeRepeated(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	t.Cleanup(func() { config.SetPassphrase("") })
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Email.SMTP.Password == "" {
		cfg.Email.SMTP.Password = "SECRET-DO-NOT-RETURN"
	}
	if err := cfg.SetPassphraseProtection("correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(s.opts.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	ctx, in := context.Background(), sendInput{id, "one"}
	untouched := func(when string, rows int) {
		t.Helper()
		got, err := s.store.GetAllRequests("alice")
		if err != nil || len(got) != rows {
			t.Errorf("%s: %d rows, %v, want %d", when, len(got), err, rows)
		}
		if tries, err := s.store.GetAutomationAttempts("alice", "send:one"); err != nil || len(tries) != 0 {
			t.Errorf("%s: the next try is blocked by %+v, %v", when, tries, err)
		}
		if n := len(relay.Recipients()); n != 0 {
			t.Errorf("%s: %d sent", when, n)
		}
	}

	config.SetPassphrase("")
	if _, err := s.send(ctx, in); !isRefusal(err, actions.Locked) {
		t.Errorf("locked: %v", err)
	}
	untouched("locked", 0)

	config.SetPassphrase("correct horse")
	relay.Reject("privacy@one.example", true)
	if _, err := s.send(ctx, in); err == nil {
		t.Error("a refused letter is not an error")
	}
	untouched("refused by the mail server", 1)

	relay.Reject("privacy@one.example", false)
	if out, err := s.send(ctx, in); err != nil || out["sent"] != true {
		t.Errorf("at last: %v, %v", out, err)
	}
}

func TestSendEmailThatMayHaveGoneStaysUncertain(t *testing.T) {
	relay := smtptest.Start(t)
	relay.AfterData("")
	s := smtpService(t, relay)
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	out, err := s.send(context.Background(), sendInput{id, "one"})
	if err != nil || out["outcome"] != "unknown" {
		t.Fatalf("%+v, %v", out, err)
	}
	if tries, err := s.store.GetAutomationAttempts("alice", "send:one"); err != nil || len(tries) != 1 || tries[0].State != "unknown" {
		t.Errorf("%+v, %v", tries, err)
	}
	if out, err := s.send(context.Background(), sendInput{id, "one"}); err != nil || out["sent"] != false {
		t.Errorf("again: %+v, %v", out, err)
	}
	if n := len(relay.Recipients()); n != 1 {
		t.Errorf("%d letters", n)
	}
}

// The person approved one letter. An answer since then may call for another,
// or for none, and neither goes out without asking again.
func TestSendEmailSendsOnlyTheApprovedLetter(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	if err := config.Update(s.opts.ConfigPath, func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Add(&history.Record{ProfileID: "alice", BrokerID: "one", BrokerName: "One", Email: "privacy@one.example", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -60)}); err != nil {
		t.Fatal(err)
	}
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	if err := s.store.UpdatePipelineStatus("alice", "one", history.PipelineRejected); err != nil {
		t.Fatal(err)
	}
	out, err := s.send(context.Background(), sendInput{id, "one"})
	if err != nil || out["sent"] != false || out["reason"] != "changed" {
		t.Errorf("%+v, %v", out, err)
	}
	if n := len(relay.Recipients()); n != 0 {
		t.Errorf("%d letters", n)
	}
	s.endBatch()
	id = beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	if out, err := s.send(context.Background(), sendInput{id, "one"}); err != nil || out["sent"] != true {
		t.Errorf("approved again: %+v, %v", out, err)
	}
}
