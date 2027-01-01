// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/imaptest"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/justinjdev/outis/internal/testenv"
)

// A person does everything through Claude except the mail account: setup, the
// first letters, a company's question, an answer and a setting.
func TestTheWholeWayThroughClaude(t *testing.T) {
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	relay, mailbox := smtptest.Start(t), imaptest.StartWith(t, imaptest.Options{})
	db := &broker.BrokerDatabase{}
	for _, id := range broker.OperatorIDs[:3] {
		db.Brokers = append(db.Brokers, broker.Broker{ID: id, Name: id + " Inc", Email: "privacy@" + id + ".example", Website: "https://" + id + ".example", Region: "us", Category: "people-search"})
	}
	brokers := filepath.Join(dir, "brokers.yaml")
	if err := db.Save(brokers); err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{ConfigPath: filepath.Join(dir, "config.yaml"), BrokerPath: brokers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c := newSettingsClient(t, s)

	// setup
	c.ok(t, "get_overview", nil)
	c.ok(t, "save_profile", m{"first_name": "Pat", "last_name": "Example", "email": "pat@example.org", "state": "TX", "country": "US"})
	if _, problem := c.call(t, "send_letters", nil); problem == "" {
		t.Fatal("no complaint without a mail account")
	}
	c.outside(t, func(cfg *config.Config) { // what the person enters on the web page
		cfg.Email, cfg.Inbox = relay.Email("pat@example.org"), mailbox.Inbox
		cfg.Options.RateLimitMs = 1
	})

	// letters
	if out := c.ok(t, "get_letters", nil); len(out["letters"].([]any)) != 3 || out["blocked"] != nil {
		t.Fatalf("letters: %v", out)
	}
	c.word = "Don't send"
	if out, problem := c.call(t, "send_letters", nil); out["started"] == true || len(relay.Recipients()) != 0 {
		t.Fatalf("sent after a no: %v %s", out, problem)
	}
	c.word = "Send"
	c.ok(t, "send_letters", nil)
	for deadline := time.Now().Add(10 * time.Second); len(relay.Recipients()) < 3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("wrote to %v", relay.Recipients())
		}
	}

	// a company asks something
	first := broker.OperatorIDs[0]
	mailbox.DeliverWithHeaders(t, "INBOX", "privacy@"+first+".example", "Re: your request", "Which city do you live in? We need it to find your records.", time.Now(), "Message-ID: <q1@"+first+".example>")
	c.ok(t, "scan_inbox", nil)
	rows, _ := c.ok(t, "list_replies", nil)["replies"].([]any)
	if len(rows) != 1 {
		t.Fatalf("replies: %v", rows)
	}
	id := rows[0].(map[string]any)["reply_id"]
	if out := c.ok(t, "get_reply", m{"reply_id": id}); !strings.Contains(toJSON(t, out), "Which city") {
		t.Errorf("reply: %v", out)
	}
	c.ok(t, "send_reply", m{"reply_id": id, "text": "I live in Sampleville."})
	if got, data := relay.Recipients(), relay.Data(); len(got) != 4 || got[3] != "privacy@"+first+".example" || !strings.Contains(data[3], "I live in Sampleville.") {
		t.Errorf("answered %v", got)
	}

	// a setting, and where things stand
	c.word = "Save"
	c.ok(t, "change_settings", set("options.daily_send_limit", "900"))
	if got := c.config(t).Options.DailySendLimit; got != 900 {
		t.Errorf("limit %d", got)
	}
	if out := c.ok(t, "get_letters", nil); len(out["letters"].([]any)) != 0 || len(out["others"].([]any)) != 3 {
		t.Errorf("afterwards: %v", out)
	}
	c.ok(t, "get_overview", nil)
	if asked := len(c.messages) + len(c.paged); asked != 5 {
		t.Errorf("%d questions for five decisions: %q and on the page %q", asked, c.messages, c.paged)
	}
}
