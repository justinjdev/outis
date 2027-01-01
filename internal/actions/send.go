// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
)

// sendTimeout bounds one letter.
const sendTimeout = 30 * time.Second

// CanSend is why no letter of p can go out now, or nil.
func (e *Env) CanSend(p config.NamedProfile) error {
	if e.Cfg == nil || !e.Cfg.HasProfile() {
		return Refusal{Blocked, "Finish setup first."}
	}
	switch LettersBlock(e.Cfg, p) {
	case "law":
		law, _ := e.Cfg.WrongStateLaw(p.Profile)
		return Refusal{Blocked, "Nothing was sent. You live in " + law.State + ", but the letters cite another law."}
	case "manual", "email":
		return Refusal{Blocked, "Nothing was sent. There is no email account to send from yet."}
	case "dryrun":
		return Refusal{Blocked, "Nothing was sent, because options.dry_run is on."}
	}
	// otherwise every letter would fail, one after the other
	if _, err := config.Reveal(e.Cfg.EmailForProfile(p).SMTP.Password); errors.Is(err, config.ErrLocked) {
		return AsRefusal(err)
	}
	return nil
}

// SentToday is how many emails left p's mailbox in the last 24 hours.
func (e *Env) SentToday(p config.NamedProfile) (int, error) {
	if e.Store == nil {
		return 0, nil
	}
	n, err := e.Store.CountSentSinceProfiles(e.Cfg.MailboxProfileIDs(p), time.Now().Add(-24*time.Hour))
	if err != nil {
		return 0, unreadable(err)
	}
	return n, nil
}

// StartSend starts sending the letters to ids, which are operators, in the
// background. shown is LetterList.Shown as the person saw it: when the letters
// are no longer those, nothing is sent.
func (e *Env) StartSend(p config.NamedProfile, ids []string, shown string, jobs *JobManager) (*Job, error) {
	if err := e.CanSend(p); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, Refusal{Invalid, "Tick at least one company first."}
	}
	return e.StartJob(p, func() ([]BrokerWithStatus, error) {
		l, err := e.Letters(p)
		if err != nil {
			return nil, err
		}
		var toSend []BrokerWithStatus
		for _, x := range l.Ready {
			if slices.Contains(ids, x.ID) {
				toSend = append(toSend, x.BrokerWithStatus)
			}
		}
		if l.Shown != shown || len(toSend) != len(ids) {
			return nil, Refusal{Changed, "Nothing was sent. The letters changed since this page was opened. Check them again below."}
		}
		return toSend, nil
	}, false, jobs)
}

// StartJob sends to the companies pick returns, in the background and within
// the daily limit unless ignoreLimit. pick runs only once the mail lock is
// held, so it sees every letter another send or process wrote before; the job
// keeps the lock until its last letter is recorded.
func (e *Env) StartJob(p config.NamedProfile, pick func() ([]BrokerWithStatus, error), ignoreLimit bool, jobs *JobManager) (*Job, error) {
	release, err := e.Hold(p.ID)
	if err != nil {
		var r Refusal
		if !errors.As(err, &r) {
			err = errors.Join(Refusal{Busy, "Outis could not check whether something else is sending. Try again in a moment."}, err)
		}
		return nil, err
	}
	toSend, err := pick()
	if err != nil {
		release()
		return nil, err
	}
	job, created := jobs.CreateIfNoActive(len(toSend), p.ID)
	if !created {
		release()
		return nil, Refusal{Busy, "A send job is already in progress"}
	}
	job.IgnoreLimit = ignoreLimit
	run := *e // the caller may go on to change its own
	jobs.sends.Go(func() {
		defer release()
		run.runSend(job, toSend)
	})
	return job, nil
}

// Stop cancels every running send and waits up to wait for the letter in hand
// to be sent and recorded. It reports whether all of them ended. No send may
// start meanwhile.
func (jm *JobManager) Stop(wait time.Duration) bool {
	jm.mu.RLock()
	for _, j := range jm.jobs {
		j.Cancel()
	}
	jm.mu.RUnlock()
	if wait <= 0 {
		return false
	}
	ended := make(chan struct{})
	go func() {
		jm.sends.Wait()
		close(ended)
	}()
	select {
	case <-ended:
		return true
	case <-time.After(wait):
		return false
	}
}

// runSend does the sending of job. The caller holds the mail lock until it
// returns, even after Cancel marks the job cancelled, so nothing else can
// overlap a letter still in flight.
func (e *Env) runSend(job *Job, toSend []BrokerWithStatus) {
	cfg := e.Cfg

	// The profile is the one the job was created for, whatever is active now.
	p, err := cfg.GetProfile(job.ProfileID)
	if err != nil {
		// The profile was removed after the job was created. Sending as
		// another profile would mail brokers in someone else's name.
		job.StopWithError("profile", fmt.Sprintf("Stopped: profile %q no longer exists. Nothing was sent.", job.ProfileID))
		log.Printf("Job stopped: profile %q no longer exists", job.ProfileID)
		return
	}

	dailyLimit := EffectiveDailyLimit(cfg)
	job.SetDailyLimit(dailyLimit)

	// count the real rolling 24h (CountSentSince), or the limit
	// resets on every resume or second "Send all" the same day
	alreadySentToday, err := e.SentToday(p)
	if err != nil {
		job.StopWithError("history", HistoryUnreadable)
		log.Printf("Job stopped: the history can't be read: %v", err)
		return
	}
	budget := max(dailyLimit-alreadySentToday, 0)
	if job.IgnoreLimit {
		budget = -1 // like send --ignore-daily-limit
		log.Printf("Job %s ignores the daily send limit", job.ID)
	}

	brokers := make([]broker.Broker, len(toSend))
	for i, b := range toSend {
		brokers[i] = b.Broker
	}
	rateLimitMs := cfg.Options.RateLimitMs
	if rateLimitMs == 0 {
		rateLimitMs = config.DefaultRateLimitMs
	}
	ctx, stop := context.WithCancel(job.Context())
	defer stop()
	account := cfg.EmailForProfile(p)
	batch := &email.Batch{
		Sender: email.NewSMTPSender(account.SMTP, account.From), Engine: e.Engine, Template: cfg.RequestTemplate(p.Profile), FollowUp: cfg.Options.FollowUp, Profile: p, Store: e.Store,
		From:      account.From,
		RateLimit: time.Duration(rateLimitMs) * time.Millisecond,
		Budget:    budget,
		// Batch retries and journals a lost record itself
		Record: func(r *history.Record) error {
			if e.Store == nil {
				return nil
			}
			return e.Store.Add(r)
		},
		Before: func(_ int, b broker.Broker, sent, failed int) { job.Update(sent, failed, b.Name, b.ID) },
		After: func(a email.Attempt) {
			job.Update(a.Sent, a.Failed, a.Broker.Name, a.Broker.ID)
			if a.Record != nil && a.Record.Status == history.StatusUnconfirmed {
				job.AddUnconfirmed()
			}
			if a.RecordErr != nil {
				// Unrecorded sends would be repeated next run: stop now.
				went := "It was sent"
				if a.Record.Status == history.StatusUnconfirmed {
					went = "It may have been sent"
				}
				job.StopWithError("history", fmt.Sprintf("Stopped: could not save the send to %s in the history (%v). %s, so don't resend it.", a.Broker.Name, a.RecordErr, went))
				stop()
			}
		},
	}
	// A cancelled job finishes the letter in hand: cut off halfway, nobody could
	// tell whether it went out.
	batch.Attempt = func(ctx context.Context, b broker.Broker) (*history.Record, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
		defer cancel()
		return email.SendRemoval(ctx, batch.Sender, batch.Engine, batch.Letter(b), batch.Profile, batch.From, b)
	}
	res := batch.Run(ctx, brokers)

	switch res.Stop {
	case email.StopDailyLimit:
		next := "Click Send all again tomorrow to send the rest, or turn on automation in Settings."
		if cfg.Schedule.Enabled || e.OS.Installed() {
			next = "Automation will send the rest once the limit frees up."
		}
		job.Pause(res.Sent, fmt.Sprintf("Daily limit of %d emails reached. %d brokers remaining. %s", dailyLimit, res.Left, next))
		log.Printf("Job paused: daily limit of %d reached (%d already sent today, %d this run), %d remaining", dailyLimit, alreadySentToday, res.Sent, res.Left)
	case email.StopAuth:
		job.StopWithError("auth", "Stopped due to repeated authentication failures. Your email provider may have rate-limited or blocked your account. Please check your email settings and try again later.")
		log.Printf("Job stopped: repeated auth failures after %d sent, %d failed", res.Sent, res.Failed)
	case email.StopNotNoted:
		job.StopWithError("history", fmt.Sprintf("Stopped: %v", res.Err))
	case email.StopCancelled:
		// whoever cancelled the job already set its status
	default:
		job.Complete()
	}
}
