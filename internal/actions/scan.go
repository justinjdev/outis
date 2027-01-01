// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/inbox"
)

// InboxError is a mailbox that could not be opened, as opposed to one that
// could not be read.
type InboxError struct{ Err error }

func (e InboxError) Error() string { return e.Err.Error() }
func (e InboxError) Unwrap() error { return e.Err }

// HasInbox reports whether p's mailbox checks are set up.
func (e *Env) HasInbox(p config.NamedProfile) bool {
	return e.Cfg != nil && e.Cfg.InboxForProfile(p).Enabled
}

// openInbox connects to p's own inbox, or to the shared one. The caller
// disconnects.
func (e *Env) openInbox(ctx context.Context, p config.NamedProfile) (*inbox.Monitor, error) {
	if !e.HasInbox(p) {
		return nil, Refusal{Blocked, "Outis isn't connected to your mailbox. Set that up in Settings in Outis first."}
	}
	m := inbox.NewMonitor(e.Cfg.InboxForProfile(p), e.Brokers.Brokers)
	if err := m.Connect(ctx); err != nil {
		return nil, InboxError{err}
	}
	return m, nil
}

// Scan reads p's mailbox and stores the brokers' replies, each under the
// profile that wrote to the broker.
func (e *Env) Scan(ctx context.Context, p config.NamedProfile, opt inbox.ScanOptions) (inbox.ScanResult, error) {
	m, err := e.openInbox(ctx, p)
	if err != nil {
		return inbox.ScanResult{}, err
	}
	defer func() { _ = m.Disconnect() }()
	return m.ScanAndStore(ctx, e.Store, opt)
}

// Unmatched lists mail that looks like a reply but matched no broker.
func (e *Env) Unmatched(ctx context.Context, p config.NamedProfile, days int) ([]inbox.Email, error) {
	m, err := e.openInbox(ctx, p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = m.Disconnect() }()
	return m.Unmatched(ctx, e.Store, days)
}

// ReplyDeps is what answering p's emails works with.
func (e *Env) ReplyDeps(p config.NamedProfile) aireply.Deps {
	from := e.Cfg.EmailForProfile(p)
	return aireply.Deps{Cfg: e.Cfg, Store: e.Store, Brokers: e.Brokers.Brokers, Sender: email.NewSMTPSender(from.SMTP, from.From)}
}

// ReadReplies lets Claude read what a mailbox check found, and tells the person
// what waits for them. The caller holds the mail lock.
func (e *Env) ReadReplies(ctx context.Context, p config.NamedProfile, asker aireply.Asker) (aireply.Report, error) {
	deps := e.ReplyDeps(p)
	deps.Asker = asker
	rep, err := aireply.Run(ctx, deps, p, time.Now())
	_, dailyErr := aireply.NotifyDaily(ctx, deps, p, time.Now())
	return rep, errors.Join(err, dailyErr)
}

// SendFormReplies answers the companies that want their web form used, if the
// person approved that reply, and returns who was written to. The caller holds
// the mail lock.
func (e *Env) SendFormReplies(ctx context.Context, p config.NamedProfile) ([]string, error) {
	deps := e.ReplyDeps(p)
	return formreply.Run(ctx, e.Cfg, e.Store, p, deps.Brokers, deps.Sender, time.Now())
}
