// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

type oneAnswer struct {
	key string
	n   int
}

func (o *oneAnswer) Ask(context.Context, aireply.Question) (aireply.Answer, aireply.Usage, error) {
	o.n++
	return aireply.Answer{Action: aireply.ActionYou, Summary: "It wants ID."}, aireply.Usage{Input: 10}, nil
}

// A cycle has Claude read a new reply once, and writes to the person about it.
func TestAutoCycleReadsRepliesWithClaude(t *testing.T) {
	claude := &oneAnswer{}
	old := newAsker
	newAsker = func(key string) aireply.Asker { claude.key = key; return claude }
	t.Cleanup(func() { newAsker = old })

	rl := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(rl, imapInbox(t))+"\nai_replies:\n  on: true\n  api_key: sk-made-up\n")
	store, err := history.NewStore(history.DBPathFor(filepath.Join(filepath.Dir(e.cfgPath), "config.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := store.Add(&history.Record{ProfileID: "default", BrokerID: "acme", BrokerName: "Acme", Status: history.StatusSent, SentAt: now.AddDate(0, 0, -5)}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: "acme", BrokerName: "Acme", ResponseType: "unknown", EmailBody: "Send ID please.", EmailFrom: "privacy@acme.example", ReceivedAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	for range 2 {
		if out, err := e.run(t, "", "auto", "--once"); err != nil {
			t.Fatalf("auto: %v\n%s", err, out)
		}
	}
	if claude.n != 1 || claude.key != "sk-made-up" {
		t.Errorf("asked %d times with key %q", claude.n, claude.key)
	}
	n := 0
	for _, d := range rl.Data() {
		if strings.Contains(d, "1 reply needs you") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d daily emails, want 1", n)
	}
}

// A company the person is writing with does not get the whole request again,
// with AI replies off too.
func TestAutoCycleHoldsACompanyAnsweredByHand(t *testing.T) {
	rl := smtptest.Start(t)
	e := texans(t, rl, "schedule:\n  all_brokers: [default]\n")
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, id := range []string{"acme", "globex", "initech"} {
		if err := store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Template: "tdpsa", Status: history.StatusSent, SentAt: now.AddDate(0, 0, -40)}); err != nil {
			t.Fatal(err)
		}
	}
	reply := &history.BrokerResponse{ProfileID: "default", BrokerID: "acme", BrokerName: "acme", ResponseType: "unknown", EmailBody: "Who are you?", EmailFrom: "privacy@acme.example", ReceivedAt: now.Add(-time.Hour)}
	if err := store.AddBrokerResponse(reply); err != nil {
		t.Fatal(err)
	}
	p := cfg.GetProfiles()[0]
	from := cfg.EmailForProfile(p)
	deps := aireply.Deps{Cfg: cfg, Store: store, Sender: email.NewSMTPSender(from.SMTP, from.From),
		Brokers: []broker.Broker{{ID: "acme", Name: "Acme Data", Email: "privacy@acme.example"}}}
	if err := aireply.SendReply(context.Background(), deps, p, reply.ID, "Please use my first letter.", now); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	out := e.cycle(t)
	got := rl.Recipients()
	slices.Sort(got)
	if !slices.Equal(got, []string{"dpo@globex.example", "dpo@initech.example", "privacy@acme.example"}) { // acme's one is the answer
		t.Errorf("recipients = %v\n%s", got, out)
	}
}
