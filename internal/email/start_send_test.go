// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package email

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/justinjdev/outis/internal/template"
)

// relayBatch sends through relay and stores in a real history in dir, the way
// the web app and the automatic cycle do.
func relayBatch(t *testing.T, relay *smtptest.Relay, dir string) *Batch {
	t.Helper()
	store, err := history.NewStore(filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	eng, err := template.NewEngine()
	if err != nil {
		t.Fatal(err)
	}
	ec := relay.Email("jane@example.org")
	return &Batch{Sender: NewSMTPSender(ec.SMTP, ec.From), Engine: eng, Template: "gdpr", From: ec.From, Budget: -1,
		Profile: config.NamedProfile{ID: "jane", Profile: config.Profile{FirstName: "Jane", LastName: "Doe", Email: "jane@example.org"}},
		Store:   store, Record: store.Add}
}

// Closing Outis between the mail server's yes and the history row must not
// send the letter again.
func TestStoppedBeforeTheRowIsNotSentAgain(t *testing.T) {
	relay, dir := smtptest.Start(t), t.TempDir()
	b := relayBatch(t, relay, dir)
	b.Record = func(*history.Record) error { panic("killed") }
	func() {
		defer func() { _ = recover() }()
		b.Run(context.Background(), brokersN(1))
	}()
	if n := len(relay.Recipients()); n != 1 {
		t.Fatalf("first run sent %d", n)
	}
	_ = b.Store.Close()

	next := relayBatch(t, relay, dir)
	if res := next.Run(context.Background(), brokersN(2)); res.Skipped != 1 || res.Sent != 1 {
		t.Errorf("next run = %+v, want a skipped and b sent", res)
	}
	if got := relay.Recipients(); len(got) != 2 || got[1] != "b@x.example" {
		t.Errorf("recipients = %v", got)
	}
	if n, _ := next.Store.CountSentSince("jane", time.Now().Add(-time.Hour)); n != 1 {
		t.Errorf("young start stored as a row: %d rows, want only b", n)
	}
	if _, ok := next.Store.UnrecordedSendSince("broker", "jane", "b"); ok {
		t.Error("the stored send to b did not end its start")
	}
}

func TestRefusedSendCanBeTriedAgain(t *testing.T) {
	relay := smtptest.Start(t)
	b := relayBatch(t, relay, t.TempDir())
	relay.Reject("a@x.example", true)
	if res := b.Run(context.Background(), brokersN(1)); res.Failed != 1 || res.Unconfirmed != 0 {
		t.Fatalf("refused: %+v", res)
	}
	relay.Reject("a@x.example", false)
	if res := b.Run(context.Background(), brokersN(1)); res.Sent != 1 {
		t.Errorf("retry: %+v", res)
	}
}

// Even a failure that could not be stored leaves nothing behind that blocks.
func TestDefiniteFailureEndsTheStart(t *testing.T) {
	relay := smtptest.Start(t)
	b := relayBatch(t, relay, t.TempDir())
	relay.Reject("a@x.example", true)
	br := brokersN(1)[0]
	if rec, err := SendRemoval(context.Background(), b.Sender, b.Engine, b.Letter(br), b.Profile, b.From, br); err != nil || rec.Status != history.StatusFailed {
		t.Fatalf("%+v %v", rec, err)
	}
	if _, ok := b.Store.UnrecordedSendSince("broker", "jane", "a"); ok {
		t.Error("a refused letter still counts as possibly sent")
	}
}

func TestUncertainSendStaysBlockedUntilStored(t *testing.T) {
	relay := smtptest.Start(t)
	relay.AfterData("")
	b := relayBatch(t, relay, t.TempDir())
	br := brokersN(1)[0]
	send := func() (*history.Record, error) {
		return SendRemoval(context.Background(), b.Sender, b.Engine, b.Letter(br), b.Profile, b.From, br)
	}
	rec, err := send()
	if err != nil || rec.Status != history.StatusUnconfirmed {
		t.Fatalf("%+v %v", rec, err)
	}
	if _, err := send(); !errors.Is(err, history.ErrMayHaveGone) || !errors.Is(err, ErrNotStarted) {
		t.Errorf("second send: %v", err)
	}
	if n := len(relay.Recipients()); n != 1 {
		t.Errorf("mailed %d times", n)
	}
}

// Another process can take a broker after this run read the journal.
func TestBatchSkipsABrokerStartedElsewhere(t *testing.T) {
	relay := smtptest.Start(t)
	b := relayBatch(t, relay, t.TempDir())
	b.Before = func(_ int, br broker.Broker, _, _ int) {
		if err := b.Store.StartSend(&history.Record{ProfileID: "jane", BrokerID: br.ID}); err != nil {
			t.Error(err)
		}
	}
	if res := b.Run(context.Background(), brokersN(1)); res.Skipped != 1 || res.Failed != 0 || len(relay.Recipients()) != 0 {
		t.Errorf("result = %+v, recipients %v", res, relay.Recipients())
	}
}

func TestNothingIsSentWhenTheStartCannotBeNoted(t *testing.T) {
	relay, dir := smtptest.Start(t), t.TempDir()
	b := relayBatch(t, relay, dir)
	if err := os.Mkdir(filepath.Join(dir, "unrecorded-sends.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	var got error
	b.After = func(a Attempt) { got = a.Err }
	if res := b.Run(context.Background(), brokersN(3)); res.Failed != 1 || res.Left != 2 || !errors.Is(got, ErrNotStarted) {
		t.Errorf("result = %+v, err %v", res, got)
	}
	if n := len(relay.Recipients()); n != 0 {
		t.Errorf("sent %d letters without a note", n)
	}
}
