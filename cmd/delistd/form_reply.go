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

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/formreply"
	"github.com/drumandbytes/delistd/internal/history"
)

// sendFormReplies answers the companies that sent a person to a web form, if
// the wording was approved in the web UI. The cycle lock must be held.
func sendFormReplies(cfg *config.Config, cfgPath string) error {
	if !formreply.Approved(cfg) {
		return nil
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
		sent, err := formreply.Run(ctx, cfg, store, p, db.Brokers, email.NewSMTPSender(from.SMTP, from.From), time.Now())
		if len(sent) > 0 {
			fmt.Printf("↩️  Asked to handle the request by email instead of a web form: %s\n", strings.Join(sent, ", "))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("reply about web forms (%s): %w", p.ID, err))
		}
	}
	return errors.Join(errs...)
}
