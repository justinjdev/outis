// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/template"
)

// sendDue emails the brokers that are due for p, up to today's limit. The
// cycle lock must be held.
func sendDue(cfg *config.Config, cfgPath string, p config.NamedProfile) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	excluded, err := notToWrite(cfg, cfgPath, p)
	if err != nil {
		return err
	}
	brokers, err := profileBrokers(cfg, p, excluded)
	if err != nil || len(brokers) == 0 {
		return err
	}

	dbPath := history.DBPathFor(cfgPath)
	store, err := openHistoryStore(dbPath)
	if err != nil {
		return fmt.Errorf("failed to initialize history: %w", err)
	}
	defer func() { _ = store.Close() }()

	if err := (&actions.Env{Cfg: cfg, Store: store}).Unconfirmed(p.ID); err != nil {
		return err
	}

	brokers, err = eligibleBrokers(store, p, brokers, cfg.Options.ResendRecheck())
	if err != nil || len(brokers) == 0 {
		return err
	}
	brokers, err = applyDailyCap(store, cfg, p, brokers, autoShare(cfg, p))
	if err != nil || len(brokers) == 0 {
		return err
	}

	engine, err := template.NewEngine()
	if err != nil {
		return fmt.Errorf("failed to initialize templates: %w", err)
	}
	if err := engine.UseConfig(cfg); err != nil {
		return fmt.Errorf("custom template: %w", err)
	}

	if len(cfg.GetProfiles()) > 1 {
		fmt.Printf("👤 Profile: %s\n", p.ID)
	}
	fmt.Printf("📤 Processing %d brokers...\n\n", len(brokers))
	return sendLoop(cfg, p, brokers, engine, store, dbPath)
}

// profileBrokers applies the list, region, category, exclusion and country
// rules to the broker database. An empty result has already been explained.
func profileBrokers(cfg *config.Config, p config.NamedProfile, excluded []string) ([]broker.Broker, error) {
	if l := cfg.Options.BrokerList; l != "" && !strings.EqualFold(l, "full") && !strings.EqualFold(l, "verified") {
		return nil, fmt.Errorf("invalid broker list %q: must be full or verified", l)
	}
	db, err := broker.LoadList(brokerFile, cfg.Options.BrokerFile, cfg.Options.BrokerList)
	if err != nil {
		return nil, fmt.Errorf("failed to load brokers: %w", err)
	}
	brokers := db.Select(nil, nil, nil, excluded, cfg.SkippedCategories(nil, nil))
	// options.regions scopes the list the way the web app does, so global
	// brokers count for any region
	scope := broker.Set(cfg.Options.Regions)
	brokers = slices.DeleteFunc(brokers, func(b broker.Broker) bool { return !b.InRegions(scope) })
	inScope := broker.ForCountry(brokers, p.Country)
	if n := len(brokers) - len(inScope); n > 0 {
		fmt.Printf("Skipping %d broker(s) that only handle other countries than %q.\n", n, country.Display(p.Country))
	}
	for i := range inScope {
		inScope[i] = inScope[i].For(p.Country)
	}
	// the rest have a form or nothing; the Forms page lists them
	inScope = slices.DeleteFunc(inScope, func(b broker.Broker) bool { return strings.TrimSpace(b.Email) == "" })
	if len(inScope) == 0 {
		fmt.Println("No brokers to process.")
	}
	return inScope, nil
}

// eligibleBrokers keeps the brokers whose wait is over and orders them by send
// priority. An empty result has already been explained.
func eligibleBrokers(store *history.Store, p config.NamedProfile, brokers []broker.Broker, recheck time.Duration) ([]broker.Broker, error) {
	statuses, err := store.GetAllBrokerStatuses(p.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to check send history: %w", err)
	}
	now := time.Now()
	due := brokers[:0:0]
	for _, b := range brokers {
		var st *history.BrokerStatus
		if h, ok := statuses[b.ID]; ok {
			st = &h
		}
		if history.MatchesFilter("eligible", st, now, recheck) {
			due = append(due, b)
		}
	}
	history.SortBySendPriority(due, func(b broker.Broker) time.Time { return statuses[b.ID].LastSent })
	if len(due) == 0 {
		fmt.Println("Nothing to send - no broker is due.")
	}
	return due, nil
}

// autoDay is an hour short of a day, so the cycle that runs a day after a full
// one finds that one's emails out of the count.
const autoDay = 23 * time.Hour

// applyDailyCap trims brokers to what may still go out today: share for this
// cycle, the automatic limit for a day and the mailbox's rolling limit
// (options.daily_send_limit), so a large list cannot blow past the provider's
// limit or read as bulk spam. It returns nil when nothing is left.
func applyDailyCap(store *history.Store, cfg *config.Config, p config.NamedProfile, brokers []broker.Broker, share int) ([]broker.Broker, error) {
	sentIn := func(d time.Duration) (int, error) {
		n, err := store.CountSentSinceProfiles(cfg.MailboxProfileIDs(p), time.Now().Add(-d))
		if err != nil {
			return 0, fmt.Errorf("failed to check daily send count: %w", err)
		}
		return n, nil
	}
	last24h, err := sentIn(24 * time.Hour)
	if err != nil {
		return nil, err
	}
	today, err := sentIn(autoDay)
	if err != nil {
		return nil, err
	}
	limit := cfg.AutoDailyLimit()
	budget := min(share, limit-today, cfg.Options.DailySendLimit-last24h)
	if budget <= 0 {
		fmt.Printf("📅 Today's emails have been sent (%d in the last 24 hours). The next ones go out tomorrow.\n", last24h)
		return nil, nil
	}
	fmt.Printf("📅 Up to %d emails now, at most %d a day (%d already sent); %d brokers are due.\n", budget, limit, today, len(brokers))
	return brokers[:min(budget, len(brokers))], nil
}

// sendLoop emails each broker in turn and prints what happened.
func sendLoop(cfg *config.Config, p config.NamedProfile, brokers []broker.Broker, engine *template.Engine, store *history.Store, dbPath string) error {
	from := cfg.EmailForProfile(p)
	rows := make([]actions.BrokerWithStatus, len(brokers))
	for i, b := range brokers {
		rows[i].Broker = b
	}
	letters, err := (&actions.Env{Cfg: cfg, Store: store}).FixLetters(p, rows)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var unrecorded []string
	sender := email.NewSMTPSender(from.SMTP, from.From)
	batch := &email.Batch{
		Store: store, Profile: p,
		// a scan doesn't wait for a cycle, so a company may answer in between
		Attempt: func(ctx context.Context, b broker.Broker) (*history.Record, error) {
			why, err := letters.LeftOut(cfg, b)
			if err != nil {
				return nil, fmt.Errorf("%w: the history can't be read: %w", email.ErrNotStarted, err)
			}
			if why != "" {
				fmt.Printf("  ⏭️  Not written to. %s\n", why)
				return nil, email.LeftOut{Why: why}
			}
			return email.SendRemoval(ctx, sender, engine, letters.For(b), p, from.From, b)
		},
		RateLimit: cfg.Options.RatePause(),
		// same bound as the web: a silent server must not hang a cycle that holds the lock
		SendTimeout: 30 * time.Second,
		Budget:      -1, // the daily cap already trimmed the list
		Before: func(i int, b broker.Broker, _, _ int) {
			fmt.Printf("[%d/%d] %s (%s)\n", i+1, len(brokers), b.Name, b.Email)
		},
		After: func(a email.Attempt) {
			switch {
			case a.Err != nil:
				fmt.Printf("  ❌ %v\n", a.Err)
			case a.Record.Status == history.StatusSent:
				fmt.Printf("  ✅ Sent successfully\n")
			case a.Record.Status == history.StatusUnconfirmed:
				fmt.Printf("  ❓ May have been sent: %s\n", a.Record.Error)
			default:
				fmt.Printf("  ❌ Failed: %s\n", a.Record.Error)
			}
			if a.RecordErr != nil {
				fmt.Printf("  ⚠️  Failed to record history: %v\n", a.RecordErr)
			}
		},
		// A mail that went out but was not recorded has no cooldown, so the
		// next run would mail that broker again: retry, then stop the run.
		Record: func(r *history.Record) error {
			var err error
			for try := range 4 {
				if try > 0 {
					time.Sleep(time.Duration(try) * 250 * time.Millisecond)
				}
				if err = store.Add(r); err == nil {
					return nil
				}
			}
			if r.Status.MayHaveGone() {
				unrecorded = append(unrecorded, r.BrokerID)
				stop()
			}
			return err
		},
	}

	res := batch.Run(ctx, brokers)
	if len(unrecorded) > 0 {
		return fmt.Errorf("STOPPED: mail to %s was or may have been sent but could not be saved to history, so it has no cooldown and a re-run would mail it again; fix the history database (%s) and do not re-send to it for 25 days",
			strings.Join(unrecorded, ", "), dbPath)
	}
	if res.Stop == email.StopAuth {
		return fmt.Errorf("stopped after %d consecutive authentication failures (%d sent, %d failed) - check your email settings", email.MaxAuthFailures, res.Sent, res.Failed)
	}
	if res.Stop == email.StopNotNoted {
		return fmt.Errorf("stopped with %d sent: %w", res.Sent, res.Err)
	}

	summary := fmt.Sprintf("\n📊 Complete: %d sent, %d failed", res.Sent, res.Failed-res.Unconfirmed)
	if res.Unconfirmed > 0 {
		summary += fmt.Sprintf(", %d may have been sent", res.Unconfirmed)
	}
	fmt.Println(summary)
	return nil
}
