// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package adidreply

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

const phoneID = "6d9f1f2e-7c34-4b4e-9a53-0c1f2d3e4a5b"

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

type fakeSender struct {
	got []email.Message
	err error
}

func (f *fakeSender) Send(_ context.Context, m email.Message) email.Result {
	f.got = append(f.got, m)
	if f.err != nil {
		return email.Result{Error: f.err}
	}
	return email.Result{Success: true, MessageID: "<sent@outis>"}
}

func setup(t *testing.T) (*config.Config, *history.Store, config.NamedProfile, broker.Broker) {
	t.Helper()
	s, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	cfg := &config.Config{Email: config.EmailConfig{From: "jane@example.com", SMTP: config.SMTPConfig{Host: "smtp.example.com"}}}
	np := config.NamedProfile{ID: "default", Profile: config.Profile{FirstName: "Jane", LastName: "Doe",
		AdvertisingIDs: []config.AdvertisingID{{Label: "phone", ID: phoneID}}}}
	return cfg, s, np, broker.Broker{ID: "teads", Name: "Teads", Email: "privacy@teads.com", Website: "https://www.teads.com"}
}

func asking() *history.BrokerResponse {
	return &history.BrokerResponse{ID: 1, ProfileID: "default", BrokerID: "teads", EmailFrom: "Teads <dpo@teads.com>", EmailSubject: "RE: Re: Erasure request", AsksAdID: true}
}

func TestRecipient(t *testing.T) {
	b := broker.Broker{Name: "Teads", Email: "privacy@teads.com", Website: "https://www.teads.com"}
	cases := []struct{ name, from, want string }{
		{"own domain", "Teads DPO <dpo@teads.com>", "dpo@teads.com"},
		{"subdomain", "help@eu.teads.com", "help@eu.teads.com"},
		{"ticketing system", "support@teads.zendesk.com", "privacy@teads.com"},
		{"lookalike", "dpo@teads.com.evil.example", "privacy@teads.com"},
		{"no-reply on own domain", "no-reply@teads.com", "privacy@teads.com"},
		{"unparseable", "garbage", "privacy@teads.com"},
	}
	for _, c := range cases {
		if got, err := Recipient(b, c.from); err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := Recipient(broker.Broker{Name: "X", Email: "noreply@x.com"}, "a@other.com"); err == nil {
		t.Error("a no-reply listed address and a foreign sender still produced a recipient")
	}
	// a free-mail broker address must not make every gmail address "its own domain"
	g := broker.Broker{Name: "G", Email: "owner@gmail.com"}
	if got, _ := Recipient(g, "someone@gmail.com"); got != "owner@gmail.com" {
		t.Errorf("free-mail sender accepted: %q", got)
	}
}

func TestPlanRefusals(t *testing.T) {
	_, store, np, b := setup(t)
	r := asking()
	r.AsksAdID = false
	if _, err := Plan(store, np, r, b, ""); err == nil {
		t.Error("planned a reply to a broker that did not ask")
	}
	r = asking()
	r.ProfileID = "other"
	if _, err := Plan(store, np, r, b, ""); err == nil {
		t.Error("planned another profile's reply")
	}
	np2 := np
	np2.AdvertisingIDs = nil
	if _, err := Plan(store, np2, asking(), b, ""); err == nil {
		t.Error("planned with no ID stored")
	}
	if _, err := Plan(store, np, asking(), b, "tablet"); err == nil {
		t.Error("unknown label accepted")
	}
	np.AdvertisingIDs = append(np.AdvertisingIDs, config.AdvertisingID{Label: "tablet", ID: "11111111-2222-3333-4444-555555555555"})
	if _, err := Plan(store, np, asking(), b, ""); err == nil || !strings.Contains(err.Error(), "phone") {
		t.Errorf("two IDs and no label: %v", err)
	}
}

func TestSendOnceAndNoLeak(t *testing.T) {
	cfg, store, np, b := setup(t)
	d, err := Plan(store, np, asking(), b, "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Subject != "Re: Erasure request" || d.To != "dpo@teads.com" {
		t.Errorf("draft = %q to %q", d.Subject, d.To)
	}
	for _, leak := range []string{"Jane", "Doe", "jane@example.com"} {
		if strings.Contains(d.Body, leak) {
			t.Errorf("body mentions %q", leak)
		}
	}
	fs := &fakeSender{err: errors.New("smtp down")}
	if _, err := Send(context.Background(), cfg, store, fs, np, d); err == nil {
		t.Fatal("failed send reported success")
	}
	fs.err = nil
	if _, err := Send(context.Background(), cfg, store, fs, np, d); err != nil {
		t.Fatalf("retry after a failed send: %v", err)
	}
	if _, err := Send(context.Background(), cfg, store, fs, np, d); !errors.Is(err, history.ErrAdIDReplySent) {
		t.Errorf("second send: %v", err)
	}
	if d2, err := Plan(store, np, asking(), b, ""); err != nil || !d2.Sent {
		t.Errorf("Plan after send: %+v, %v", d2, err)
	}
	if len(fs.got) != 2 { // the failed attempt and the one success
		t.Errorf("sent %d messages, want 2 attempts", len(fs.got))
	}
	// a timeout may have been delivered: the slot stays, so a retry cannot mail twice
	cfg2, store2, np2, b2 := setup(t)
	d3, _ := Plan(store2, np2, asking(), b2, "")
	if _, err := Send(context.Background(), cfg2, store2, &fakeSender{err: timeoutErr{}}, np2, d3); err == nil || !strings.Contains(err.Error(), "check your Sent folder") {
		t.Errorf("timeout: %v", err)
	}
	if _, err := Send(context.Background(), cfg2, store2, &fakeSender{}, np2, d3); !errors.Is(err, history.ErrAdIDReplySent) {
		t.Errorf("retry after a timeout: %v", err)
	}
	r := asking()
	r.Unverified = true
	if d4, _ := Plan(store2, np2, r, b2, ""); !d4.Unverified {
		t.Error("unverified reply not flagged")
	}
	cfg.Options.DryRun = true
	if _, err := Send(context.Background(), cfg, store, fs, np, d); err == nil {
		t.Error("sent in dry-run")
	}
}

func TestLostFinalReplyKeepsTheSlot(t *testing.T) {
	cfg, store, np, b := setup(t)
	d, err := Plan(store, np, asking(), b, "")
	if err != nil {
		t.Fatal(err)
	}
	relay := smtptest.Start(t)
	relay.AfterData("")
	ec := relay.Email("me@example.org")
	_, err = Send(context.Background(), cfg, store, email.NewSMTPSender(ec.SMTP, ec.From), np, d)
	if err == nil || strings.Count(err.Error(), "Sent folder") != 1 || !strings.Contains(err.Error(), "check your Sent folder") {
		t.Errorf("lost reply: %v", err)
	}
	if _, err := Send(context.Background(), cfg, store, &fakeSender{}, np, d); !errors.Is(err, history.ErrAdIDReplySent) {
		t.Errorf("retry after a lost reply: %v", err)
	}
}

type silentFail struct{}

func (silentFail) Send(context.Context, email.Message) email.Result { return email.Result{} }

func TestPlanAndSendEdgeCases(t *testing.T) {
	cfg, store, np, b := setup(t)

	// no usable address: nothing listed and a sender on another domain
	noAddr := b
	noAddr.Email = ""
	r := asking()
	r.EmailFrom = "someone@elsewhere.example"
	if _, err := Plan(store, np, r, noAddr, ""); err == nil {
		t.Error("planned with no address to send to")
	}
	if _, err := Plan(store, np, nil, b, ""); err == nil {
		t.Error("planned with no reply")
	}

	// subject: line breaks flattened, empty gets a default, long ones are cut
	for in, want := range map[string]string{
		"Re: AW: hello\r\nBcc: x@y": "Re: hello  Bcc: x@y",
		"":                          "Re: Erasure request",
		"RE:":                       "Re: Erasure request",
	} {
		if got := Subject(in); got != want {
			t.Errorf("Subject(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Subject(strings.Repeat("x", 400)); len([]rune(got)) != len("Re: ")+150 {
		t.Errorf("long subject not cut: %d", len([]rune(got)))
	}

	// a sender that fails without saying why still frees the slot
	d, _ := Plan(store, np, asking(), b, "")
	if _, err := Send(context.Background(), cfg, store, silentFail{}, np, d); err == nil || !strings.Contains(err.Error(), "unknown error") {
		t.Errorf("silent failure: %v", err)
	}
	if again, _ := Plan(store, np, asking(), b, ""); again.Sent {
		t.Error("a failed send kept its slot")
	}

	// no sending account
	cfg.Email = config.EmailConfig{}
	fs := &fakeSender{}
	if _, err := Send(context.Background(), cfg, store, fs, np, d); err == nil || len(fs.got) != 0 {
		t.Errorf("sent without an account: %v", err)
	}

	// a cancelled context is treated as maybe-delivered
	cfg2, store2, np2, b2 := setup(t)
	d2, _ := Plan(store2, np2, asking(), b2, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Send(ctx, cfg2, store2, &fakeSender{err: errors.New("boom")}, np2, d2); err == nil || !strings.Contains(err.Error(), "check your Sent folder") {
		t.Errorf("cancelled send: %v", err)
	}
}

func TestSendKeepsToTheDailyLimit(t *testing.T) {
	cfg, store, np, b := setup(t)
	cfg.Options.DailySendLimit = 1
	np.AdvertisingIDs = append(np.AdvertisingIDs, config.AdvertisingID{Label: "tablet", ID: "11111111-2222-3333-4444-555555555555"})
	fs := &fakeSender{err: errors.New("smtp down")}
	phone, err := Plan(store, np, asking(), b, "phone")
	if err != nil {
		t.Fatal(err)
	}
	count := func() int {
		n, err := store.CountSentSinceProfiles([]string{"default"}, time.Now().Add(-24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := Send(context.Background(), cfg, store, fs, np, phone); err == nil || count() != 0 {
		t.Errorf("failed send: %v, counted %d", err, count())
	}
	fs.err = nil
	if _, err := Send(context.Background(), cfg, store, fs, np, phone); err != nil || count() != 1 {
		t.Fatalf("send: %v, counted %d", err, count())
	}
	tablet, err := Plan(store, np, asking(), b, "tablet")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Send(context.Background(), cfg, store, fs, np, tablet); err == nil || !strings.Contains(err.Error(), "daily limit of 1") || len(fs.got) != 2 {
		t.Errorf("over the limit: %v, %d attempts", err, len(fs.got))
	}
	cfg.Options.DailySendLimit = 2
	if _, err := Send(context.Background(), cfg, store, fs, np, tablet); err != nil {
		t.Errorf("the refusal kept the slot: %v", err)
	}
}
