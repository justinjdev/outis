// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package formreply answers a company that says "use our web form": it asks
// once, politely, to have the request that was already made handled by email.
// The wording is fixed, and nothing goes out until the person has approved it.
package formreply

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/drumandbytes/delistd/internal/adidreply"
	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/history"
)

// wording is the whole reply. It names no law, because the letters it follows
// up on cite different ones and none clearly says a company must accept email.
const wording = `Hello,

Thank you for your reply. I already sent you my request by email on {{date}}. That email has what you need to find my records, and it still stands.

Please handle it from that email, so I don't have to give my details again on a web form.

If you can't, please tell me why, and what is missing. Otherwise, please confirm by email once it is done.

Thank you,
{{name}}
`

const (
	// maxAge keeps the first run after an approval from answering old mail.
	maxAge = 30 * 24 * time.Hour
	// maxFailures in one run mean the account is at fault, not a company.
	maxFailures = 3
	sendTimeout = 30 * time.Second
)

// Digest identifies the wording, so an approval holds only for the text the
// person read.
func Digest() string {
	sum := sha256.Sum256([]byte(wording))
	return hex.EncodeToString(sum[:])
}

// Approved reports whether the person approved the wording as it is now.
func Approved(cfg *config.Config) bool {
	return cfg != nil && cfg.Options.FormReplyApproved == Digest()
}

// Preview is the reply as p sends it, with the one part that differs named.
func Preview(p config.NamedProfile) string { return body(p, "[the date of your letter]") }

func body(p config.NamedProfile, date string) string {
	return strings.NewReplacer("{{date}}", date, "{{name}}", strings.TrimSpace(p.FirstName+" "+p.LastName)).Replace(wording)
}

type draft struct {
	broker     broker.Broker
	responseID int64
	msg        email.Message
}

// due lists the replies to send for p now, oldest answer first.
func due(cfg *config.Config, store *history.Store, p config.NamedProfile, brokers []broker.Broker, now time.Time) ([]draft, error) {
	latest, err := store.LatestRequests(p.ID)
	if err != nil {
		return nil, err
	}
	requests := map[string]history.Record{}
	for _, r := range latest {
		if r.Status == history.StatusSent && r.PipelineStatus == history.PipelineFormRequired {
			requests[r.BrokerID] = r
		}
	}
	if len(requests) == 0 {
		return nil, nil
	}
	replied, err := store.FormReplied(p.ID)
	if err != nil {
		return nil, err
	}
	tasks, err := store.GetPendingTasks(p.ID, "", "")
	if err != nil {
		return nil, err
	}
	for _, t := range tasks { // the person, or an agent, is on the form or done with it
		if t.TaskType == history.TaskManualForm || t.TaskType == history.TaskCaptcha {
			replied[t.BrokerID] = true
		}
	}
	answers, err := store.GetBrokerResponses(p.ID, "", false, -1)
	if err != nil {
		return nil, err
	}
	newest := map[string]history.BrokerResponse{}
	for _, a := range answers {
		if n, ok := newest[a.BrokerID]; !ok || a.ReceivedAt.After(n.ReceivedAt) {
			newest[a.BrokerID] = a
		}
	}
	db := broker.BrokerDatabase{Brokers: brokers}
	var out []draft
	for _, b := range db.Select(nil, nil, nil, cfg.Options.ExcludedBrokers, cfg.Options.ExcludedCategories) {
		req, asked := requests[b.ID]
		a, answered := newest[b.ID]
		switch {
		case !asked, !answered, replied[b.ID]:
			continue
		case a.ResponseType != "form_required", a.NeedsReview, a.Unverified:
			continue
		case a.ReceivedAt.Before(req.SentAt.Truncate(time.Second)), now.Sub(a.ReceivedAt) > maxAge:
			continue
		}
		b = b.For(p.Country)
		to, err := adidreply.Recipient(b, a.EmailFrom)
		if err != nil {
			continue // only a no-reply mailbox: the form is the one way left
		}
		out = append(out, draft{broker: b, responseID: a.ID, msg: email.Message{
			To: to, From: cfg.EmailForProfile(p).From, Subject: adidreply.Subject(a.EmailSubject), Body: body(p, req.SentAt.Format("January 2, 2006")),
			// the letter's own ID keeps the company's next answer matched to it
			InReplyTo: a.MessageID, References: []string{req.MessageID, a.MessageID},
		}})
	}
	return out, nil
}

// Run sends the replies that are due for p and returns the companies written
// to. The caller holds the cycle lock.
func Run(ctx context.Context, cfg *config.Config, store *history.Store, p config.NamedProfile, brokers []broker.Broker, sender email.Sender, now time.Time) ([]string, error) {
	if !Approved(cfg) || cfg.Options.DryRun || cfg.IsManualSend() || !cfg.EmailForProfile(p).Configured() {
		return nil, nil
	}
	drafts, err := due(cfg, store, p, brokers, now)
	if err != nil || len(drafts) == 0 {
		return nil, err
	}
	used, err := store.CountSentSinceProfiles(cfg.MailboxProfileIDs(p), now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	limit := cfg.Options.DailySendLimit
	if limit <= 0 {
		limit = config.DefaultDailySendLimit
	}
	drafts = drafts[:min(len(drafts), max(0, limit-used))]

	var sent []string
	var errs []error
	for i, d := range drafts {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(cfg.Options.RateLimitMs) * time.Millisecond):
			}
		}
		if ctx.Err() != nil || len(errs) == maxFailures {
			break
		}
		if err := send(ctx, store, p.ID, d, sender); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.broker.Name, err))
			continue
		}
		sent = append(sent, d.broker.Name)
	}
	return sent, errors.Join(errs...)
}

// send takes the company's slot first, so nothing can send it a second reply.
func send(ctx context.Context, store *history.Store, profileID string, d draft, sender email.Sender) error {
	if err := store.ClaimFormReply(profileID, d.broker.ID); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	res := sender.Send(ctx, d.msg)
	switch {
	case res.Success:
		return store.FinishFormReply(profileID, d.broker.ID, d.responseID, true)
	case res.Uncertain:
		return res.Error // it may have arrived: the slot stays taken
	case res.Rejected:
		return errors.Join(res.Error, store.FinishFormReply(profileID, d.broker.ID, d.responseID, false))
	}
	return errors.Join(res.Error, store.ReleaseFormReply(profileID, d.broker.ID))
}
