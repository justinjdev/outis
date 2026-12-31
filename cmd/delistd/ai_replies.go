// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/drumandbytes/delistd/internal/aireply"
	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/history"
)

// newAsker is replaced in tests.
var newAsker = func(key string) aireply.Asker { return aireply.NewClaude(key) }

// readReplies lets Claude read the new replies, if the person turned that on in
// the web UI. The cycle lock must be held.
func readReplies(cfg *config.Config, cfgPath string) error {
	if !cfg.AIReplies.Active() {
		return nil
	}
	key, err := config.Reveal(cfg.AIReplies.APIKey)
	if err != nil {
		return fmt.Errorf("AI replies: %w", err)
	}
	db, err := broker.LoadList(brokerFile, cfg.Options.BrokerFile, cfg.Options.BrokerList)
	if err != nil {
		return fmt.Errorf("failed to load brokers: %w", err)
	}
	store, err := openHistoryStore(history.DBPathFor(cfgPath))
	if err != nil {
		return fmt.Errorf("failed to initialize history: %w", err)
	}
	defer func() { _ = store.Close() }()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var errs []error
	for _, p := range cfg.GetProfiles() {
		from := cfg.EmailForProfile(p)
		deps := aireply.Deps{Cfg: cfg, Store: store, Brokers: db.Brokers, Asker: newAsker(key), Sender: email.NewSMTPSender(from.SMTP, from.From)}
		rep, err := aireply.Run(ctx, deps, p, time.Now())
		fmt.Printf("🤖 Claude read %d replies.\n", rep.Read)
		if len(rep.Sent) > 0 {
			fmt.Printf("   Answered: %s\n", strings.Join(rep.Sent, ", "))
		}
		if len(rep.Waiting) > 0 {
			fmt.Printf("   Waiting for you: %s\n", strings.Join(rep.Waiting, ", "))
		}
		if rep.Limit {
			fmt.Println("   Stopped at this month's spending limit.")
		}
		_, dailyErr := aireply.NotifyDaily(ctx, deps, p, time.Now())
		if err := errors.Join(err, dailyErr); err != nil {
			errs = append(errs, fmt.Errorf("AI replies (%s): %w", p.ID, err))
		}
	}
	return errors.Join(errs...)
}

// answeredCompanies are the ones a cycle must not send the whole request again.
func answeredCompanies(cfg *config.Config, cfgPath string, p config.NamedProfile) ([]string, error) {
	if !cfg.AIReplies.Active() {
		return nil, nil
	}
	store, err := openHistoryStore(history.DBPathFor(cfgPath))
	if err != nil {
		return nil, err
	}
	defer func() { _ = store.Close() }()
	return aireply.Holding(cfg, store, p, time.Now())
}
