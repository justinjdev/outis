// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/inbox"
)

// scanTimeout bounds one inbox's connect and scan, so a hung server cannot
// hold the cycle lock.
const scanTimeout = 5 * time.Minute

// scanInboxes reads every connected mailbox for broker replies of the last
// days, one after the other. A broken one must not hide the others.
func scanInboxes(cfg *config.Config, cfgPath string, days int) error {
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
	for _, in := range cfg.ConfiguredInboxes() {
		errs = append(errs, scanInbox(ctx, in, db, store, days))
	}
	return errors.Join(errs...)
}

// scanInbox classifies and stores one inbox's broker replies.
func scanInbox(ctx context.Context, in config.InboxConfig, db *broker.BrokerDatabase, store *history.Store, days int) error {
	ctx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	monitor := inbox.NewMonitor(in, db.Brokers)
	if err := monitor.Connect(ctx); err != nil {
		return fmt.Errorf("failed to connect to inbox %s: %w", in.Email, err)
	}
	defer func() { _ = monitor.Disconnect() }()

	res, err := monitor.ScanAndStore(ctx, store, inbox.ScanOptions{Days: days})
	if err != nil {
		return err
	}
	fmt.Printf("📬 Found %d emails from data brokers in %s, %d new\n", res.Summary.Total, in.Email, len(res.New))
	for _, r := range res.New {
		fmt.Printf("   %s: %s\n", r.Email.BrokerName, r.Type)
	}
	if res.Archived > 0 {
		fmt.Printf("📁 Archived %d emails to '%s'\n", res.Archived, in.ArchiveFolder)
	}
	if res.AccountReplies > 0 {
		fmt.Printf("📨 %d new replies to account deletion emails; see the Accounts page\n", res.AccountReplies)
	}
	return nil
}
