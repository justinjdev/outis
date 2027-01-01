// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

func TestSendEmailThatCannotBeWrittenIsNotClaimed(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	was := s.active.Letters
	broken := *s.active.Config
	broken.Options.Template = "no-such-letter"
	var err error
	if s.active.Letters, err = (&actions.Env{Cfg: &broken, Store: s.store}).FixLetters(s.active.Profile, []actions.BrokerWithStatus{{Broker: s.active.Brokers["one"]}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.send(context.Background(), sendInput{id, "one"}); err == nil || !strings.Contains(err.Error(), "render") {
		t.Fatalf("a letter that can't be written: %v", err)
	}
	if tries, err := s.store.GetAutomationAttempts("alice", "send:one"); err != nil || len(tries) != 0 {
		t.Errorf("the next try is blocked by %+v, %v", tries, err)
	}
	s.active.Letters = was
	if out, err := s.send(context.Background(), sendInput{id, "one"}); err != nil || out["sent"] != true {
		t.Errorf("next try: %+v, %v", out, err)
	}
}

func TestSendEmailSaysWhatCouldNotBeRecorded(t *testing.T) {
	for name, c := range map[string]struct {
		refuse    bool
		says, not string
	}{
		"refused":  {true, "was not sent", "may have been"},
		"accepted": {false, "may have been sent", "was not sent"},
	} {
		t.Run(name, func(t *testing.T) {
			relay := smtptest.Start(t)
			s := smtpService(t, relay)
			id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
			relay.Reject("privacy@one.example", c.refuse)
			db, err := sql.Open("sqlite", history.DBPathFor(s.opts.ConfigPath))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			if _, err := db.Exec(`CREATE TRIGGER full BEFORE INSERT ON removal_requests BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
				t.Fatal(err)
			}
			_, err = s.send(context.Background(), sendInput{id, "one"})
			if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), c.not) || !strings.Contains(err.Error(), "disk full") {
				t.Errorf("%v", err)
			}
			if tries, err := s.store.GetAutomationAttempts("alice", "send:one"); err != nil || len(tries) != 1 {
				t.Errorf("claim: %+v, %v", tries, err)
			}
		})
	}
}

// The chat closes, or Outis does, while send_email hands over its letter.
func TestSendEmailFinishesItsLetterWhenTheClientCloses(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	held := relay.Hold(t)
	changeConfig(t, s, func(c *config.Config) { c.Email.SMTP.Port = held.Port })
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	ctx, leave := context.WithCancel(context.Background())
	go func() {
		for held.Connections.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		leave()
		time.Sleep(50 * time.Millisecond)
		held.Release()
	}()
	if out, err := s.send(ctx, sendInput{id, "one"}); err != nil || out["sent"] != true {
		t.Errorf("%+v, %v", out, err)
	}
	if rows, err := s.store.GetAllRequests("alice"); err != nil || len(rows) != 1 || rows[0].Status != history.StatusSent || len(relay.Data()) != 1 {
		t.Errorf("%+v, %v, %d letters", rows, err, len(relay.Data()))
	}
}
