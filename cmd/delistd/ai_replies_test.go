// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/aireply"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/smtptest"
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
