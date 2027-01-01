// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package email

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/smtptest"
)

func TestBatchStopsWhenLocked(t *testing.T) {
	relay := smtptest.Start(t)
	b := relayBatch(t, relay, t.TempDir())
	cfg := &config.Config{Email: config.EmailConfig{SMTP: config.SMTPConfig{Password: "made-up"}}}
	t.Cleanup(func() { config.SetPassphrase("") })
	if err := cfg.SetPassphraseProtection("correct horse"); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/config.yaml"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	b.Sender.config.Password = cfg.Email.SMTP.Password
	config.SetPassphrase("")
	res := b.Run(context.Background(), brokersN(3))
	if res.Stop != StopNotNoted || !errors.Is(res.Err, config.ErrLocked) || res.Left != 3 || res.Failed != 0 {
		t.Errorf("%+v", res)
	}
	if rows, err := b.Store.GetAllRequests("jane"); err != nil || len(rows) != 0 || len(relay.Recipients()) != 0 {
		t.Errorf("%d rows, %d sent, %v", len(rows), len(relay.Recipients()), err)
	}
}

// Stopping a batch lets the letter in hand finish: cut off halfway, nobody
// could tell whether it went out.
func TestStoppedBatchFinishesTheLetterInHand(t *testing.T) {
	relay := smtptest.Start(t)
	b := relayBatch(t, relay, t.TempDir())
	b.SendTimeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	b.Before = func(int, broker.Broker, int, int) { cancel() }
	res := b.Run(ctx, brokersN(2))
	if res.Sent != 1 || res.Unconfirmed != 0 || res.Stop != StopCancelled || res.Left != 1 {
		t.Errorf("%+v", res)
	}
}
