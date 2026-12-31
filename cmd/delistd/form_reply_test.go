// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/formreply"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/smtptest"
)

// A cycle sends the approved reply after it has read the mailbox.
func TestAutoCycleSendsTheFormReply(t *testing.T) {
	rl := smtptest.Start(t)
	cfg := relayConfig(rl, imapInbox(t))
	if !strings.Contains(cfg, "options:\n") {
		t.Fatalf("no options block in:\n%s", cfg)
	}
	e := newCLIEnv(t, strings.Replace(cfg, "options:\n", "options:\n  form_reply_approved: "+formreply.Digest()+"\n", 1))
	store, err := history.NewStore(history.DBPathFor(filepath.Join(filepath.Dir(e.cfgPath), "config.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := store.Add(&history.Record{ProfileID: "default", BrokerID: "acme", BrokerName: "Acme", Status: history.StatusSent, SentAt: now.AddDate(0, 0, -5)}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: "acme", BrokerName: "Acme", ResponseType: "form_required", FormURL: "https://acme.example/f", EmailFrom: "privacy@acme.example", ReceivedAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := store.OverridePipelineStatus("default", "acme", history.PipelineFormRequired); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	for range 2 {
		if out, err := e.run(t, "", "auto", "--once"); err != nil {
			t.Fatalf("auto: %v\n%s", err, out)
		}
	}
	n := 0
	for _, d := range rl.Data() {
		if strings.Contains(d, "handle it from that email") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d form replies after two cycles, want 1", n)
	}
}
