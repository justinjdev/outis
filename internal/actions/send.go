// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/template"
)

// sendTimeout bounds one letter.
const sendTimeout = 30 * time.Second

// CountryMissing is what to do when nothing says which law the letters go by.
const CountryMissing = "Your profile doesn’t say where you live, so Outis can’t tell which law applies. Add your country, and your state in the US, under Settings."

// CanSend is why no letter of p can go out now, or nil.
func (e *Env) CanSend(p config.NamedProfile) error {
	if e.Cfg == nil || !e.Cfg.HasProfile() {
		return Refusal{Blocked, "Finish setup first."}
	}
	switch LettersBlock(e.Cfg, p) {
	case "country":
		return Refusal{Blocked, "Nothing was sent. " + CountryMissing}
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

// Due are the companies of ids, which are operators, if the letters are still
// the ones shown stands for: LetterList.Shown as the person saw it.
func (e *Env) Due(p config.NamedProfile, ids []string, shown string) ([]BrokerWithStatus, error) {
	if err := e.CanSend(p); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, Refusal{Invalid, "Tick at least one company first."}
	}
	l, err := e.Letters(p)
	if err != nil {
		return nil, err
	}
	var due []BrokerWithStatus
	for _, x := range l.Ready {
		if slices.Contains(ids, x.ID) {
			due = append(due, x.BrokerWithStatus)
		}
	}
	if l.Shown != shown || len(due) != len(ids) {
		return nil, Refusal{Changed, "Nothing was sent. The letters changed since this page was opened. Check them again below."}
	}
	return due, nil
}

// StartSend starts sending the letters Due finds, in the background. When they
// are no longer those the person saw, nothing is sent.
func (e *Env) StartSend(p config.NamedProfile, ids []string, shown string, jobs *JobManager) (*Job, error) {
	if err := e.CanSend(p); err != nil {
		return nil, err
	}
	p, err := e.Cfg.GetProfile(p.ID) // the one the job writes for; the caller's may be older
	if err != nil {
		return nil, Refusal{Invalid, err.Error()}
	}
	run, err := e.fixed()
	if err != nil {
		return nil, err
	}
	due := func() ([]BrokerWithStatus, error) { return run.Due(p, ids, shown) }
	// asked once more when the letters are fixed: an answer stored just before
	// could have given another one than shown
	return run.startJob(p, due, func() error { _, err := due(); return err }, false, jobs)
}

// fixed is e with a template engine of its own, set up from e.Cfg. The web
// server's one follows every change of the settings.
func (e *Env) fixed() (*Env, error) {
	engine, err := template.NewEngine()
	if err == nil {
		err = engine.UseConfig(e.Cfg)
	}
	if err != nil {
		return nil, Refusal{Blocked, "Nothing was sent. Could not write the letters: " + err.Error()}
	}
	own := *e
	own.Engine = engine
	return &own, nil
}

// StartJob sends to the companies pick returns, in the background and within
// the daily limit unless ignoreLimit. pick runs only once the mail lock is
// held, so it sees every letter another send or process wrote before; the job
// keeps the lock until its last letter is recorded. All its letters are written
// under e.Cfg, whatever is saved meanwhile.
func (e *Env) StartJob(p config.NamedProfile, pick func() ([]BrokerWithStatus, error), ignoreLimit bool, jobs *JobManager) (*Job, error) {
	return e.startJob(p, pick, func() error { return nil }, ignoreLimit, jobs)
}

// startJob is StartJob with a last check once every letter is fixed.
func (e *Env) startJob(p config.NamedProfile, pick func() ([]BrokerWithStatus, error), check func() error, ignoreLimit bool, jobs *JobManager) (*Job, error) {
	run, err := e.fixed()
	if err != nil {
		return nil, err
	}
	release, err := e.Hold(p.ID)
	if err != nil {
		var r Refusal
		if !errors.As(err, &r) {
			err = errors.Join(Refusal{Busy, "Outis could not check whether something else is sending. Try again in a moment."}, err)
		}
		return nil, err
	}
	started := false
	defer func() { // also when pick panics, which a web handler survives
		if !started {
			release()
		}
	}()
	toSend, err := pick()
	if err != nil {
		return nil, err
	}
	letters, err := run.FixLetters(p, toSend)
	if err != nil {
		return nil, err
	}
	if err := check(); err != nil {
		return nil, err
	}
	job, created := jobs.CreateIfNoActive(len(toSend), p.ID)
	if !created {
		return nil, Refusal{Busy, "A send job is already in progress"}
	}
	job.IgnoreLimit = ignoreLimit
	job.Locked(func() { job.sending = true })
	started = true
	jobs.sends.Go(func() {
		defer release()
		defer job.ended()
		run.runSend(job, toSend, letters)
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
func (e *Env) runSend(job *Job, toSend []BrokerWithStatus, letters *FixedLetters) {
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
	pause := cfg.Options.RatePause()
	if pause == 0 {
		pause = config.DefaultRateLimitMs * time.Millisecond
	}
	ctx, stop := context.WithCancel(job.Context())
	defer stop()
	settled, why := make([]bool, len(toSend)), make([]string, len(toSend))
	at := 0          // the company in hand
	var halted *halt // why the job can't go on
	batch := &email.Batch{
		Engine: e.Engine, Profile: p, Store: e.Store, // Attempt has the sender and the letters
		From:      cfg.EmailForProfile(p).From,
		RateLimit: pause,
		Budget:    budget,
		// Batch retries and journals a lost record itself
		Record: func(r *history.Record) error {
			if e.Store == nil {
				return nil
			}
			return e.Store.Add(r)
		},
		Before: func(i int, b broker.Broker, sent, failed int) {
			at = i
			job.Update(sent, failed, b.Name, b.ID)
		},
		Skipped: func(i int, _ broker.Broker) { why[i] = "It has no email address." },
		After: func(a email.Attempt) {
			settled[a.Index] = true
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
		var account config.EmailConfig // with the password as it is now
		if account, why[at], halted = e.recheck(p, b, letters, job.IgnoreLimit); halted != nil {
			stop()
			return nil, email.LeftOut{Why: halted.text}
		}
		if why[at] != "" {
			return nil, email.LeftOut{Why: why[at]}
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
		defer cancel()
		return email.SendRemoval(ctx, email.NewSMTPSender(account.SMTP, account.From), batch.Engine, letters.For(b), batch.Profile, batch.From, b)
	}
	res := batch.Run(ctx, brokers)

	end := len(toSend) - res.Left
	if halted != nil {
		end = at
	}
	var skipped []SkippedCompany
	for i, b := range toSend[:end] {
		if !settled[i] {
			skipped = append(skipped, SkippedCompany{b.Name, cmp.Or(why[i], MayHaveGone)})
		}
	}
	job.Locked(func() { job.Skipped = skipped })
	left := len(toSend) - end

	atLimit := func(limit int) {
		next := "Click Send all again tomorrow to send the rest, or turn on automation in Settings."
		if cfg.Schedule.Enabled || e.OS.Installed() {
			next = "Automation will send the rest that it is set to write to, once the limit frees up."
		}
		job.Pause(res.Sent, fmt.Sprintf("Daily limit of %d emails reached. %d brokers remaining. %s", limit, left, next))
		log.Printf("Job paused: daily limit of %d reached (%d already sent before, %d this run), %d remaining", limit, alreadySentToday, res.Sent, left)
	}
	if halted != nil {
		if halted.limit > 0 {
			job.SetDailyLimit(halted.limit)
			atLimit(halted.limit)
			return
		}
		job.StopWithError(halted.kind, fmt.Sprintf("Stopped: %s. %d not written to.", halted.text, left))
		log.Printf("Job stopped: %s", halted.text)
		return
	}
	switch res.Stop {
	case email.StopDailyLimit:
		atLimit(dailyLimit)
	case email.StopAuth:
		job.StopWithError("auth", "Stopped due to repeated authentication failures. Your email provider may have rate-limited or blocked your account. Please check your email settings and try again later.")
		log.Printf("Job stopped: repeated auth failures after %d sent, %d failed", res.Sent, res.Failed)
	case email.StopNotNoted:
		job.StopWithError("history", fmt.Sprintf("Stopped: %v", res.Err))
	case email.StopCancelled:
		// cancelled, see ended, or stopped with its reason already set
	default:
		job.Complete()
	}
}

// MayHaveGone is why a company whose letter was started but never recorded gets
// no other one.
const MayHaveGone = "The letter may already have gone. Check your Sent folder before writing again."

// halt is why a job ends before its list does. limit is set for the daily limit.
type halt struct {
	kind, text string
	limit      int
}

// FixedLetters are the letters of one send, chosen when it starts. A scan does
// not wait for a send, and choosing again after it stored an answer would turn
// a follow-up into a whole new request.
type FixedLetters struct {
	env     *Env
	profile config.NamedProfile
	letters map[string]email.Letter
	due     map[string]bool
	before  map[string]history.BrokerStatus // where each company stood at the start
}

// FixLetters chooses the letter to each of rows. Their Waiting says who was not
// due to begin with, and is written to all the same.
func (e *Env) FixLetters(p config.NamedProfile, rows []BrokerWithStatus) (*FixedLetters, error) {
	f := &FixedLetters{env: e, profile: p, letters: map[string]email.Letter{}, due: map[string]bool{}}
	if e.Store != nil { // ChooseLetter would give the plain letter
		var err error
		if f.before, err = e.Store.GetAllBrokerStatuses(p.ID); err != nil {
			return nil, unreadable(err)
		}
	}
	for _, b := range rows {
		f.letters[b.ID], f.due[b.ID] = e.LetterFor(p, b.Broker), !b.Waiting
	}
	return f, nil
}

// For is the letter to b.
func (f *FixedLetters) For(b broker.Broker) email.Letter { return f.letters[b.ID] }

// LeftOut is asked right before the letter to b goes out: why b gets none after
// all, or "". cfg has the settings of now.
func (f *FixedLetters) LeftOut(cfg *config.Config, b broker.Broker) (string, error) {
	return f.changed(cfg, b, func(st history.BrokerStatus) bool {
		if f.due[b.ID] {
			return !history.MatchesFilter("eligible", &st, time.Now(), cfg.Options.ResendRecheck())
		}
		return st.Status.MayHaveGone() && !st.LastSent.Equal(f.before[b.ID].LastSent)
	})
}

// Answered is LeftOut for a letter the person may have approved trying again:
// one sent since the start is theirs to judge, and only an answer counts.
func (f *FixedLetters) Answered(cfg *config.Config, b broker.Broker) (string, error) {
	return f.changed(cfg, b, func(history.BrokerStatus) bool { return false })
}

func (f *FixedLetters) changed(cfg *config.Config, b broker.Broker, written func(history.BrokerStatus) bool) (string, error) {
	store := f.env.Store
	if store == nil {
		return "", nil
	}
	held, err := aireply.Holding(cfg, store, f.profile, time.Now())
	if err != nil {
		return "", err
	}
	if slices.Contains(held, b.ID) {
		return "It answered, and its reply is being handled.", nil
	}
	statuses, err := store.GetAllBrokerStatuses(f.profile.ID)
	if err != nil {
		return "", err
	}
	if st, known := statuses[b.ID]; known && (written(st) || !unanswered(st.Pipeline) && st.Pipeline != f.before[b.ID].Pipeline) {
		return "It is not due a letter any more: it answered, or was written to meanwhile.", nil
	}
	if is, was := f.env.LetterFor(f.profile, b), f.letters[b.ID]; is.Template != was.Template || !is.Original.Equal(was.Original) {
		return "It answered, or its deadline passed meanwhile, so this letter no longer fits.", nil
	}
	return "", nil
}

// unanswered reports a stage that says nothing about what the company did.
func unanswered(stage history.PipelineStatus) bool {
	return slices.Contains([]history.PipelineStatus{"", history.PipelineEmailSent, history.PipelineUnconfirmed}, stage)
}

// recheck reads the settings and the history again before the letter to b,
// since a send can take hours: the account to send from, and why b gets none or
// why nobody does any more. What the letters say does not change: the job has
// its profile, settings and template engine from the start, see fixed.
func (e *Env) recheck(p config.NamedProfile, b broker.Broker, letters *FixedLetters, ignoreLimit bool) (account config.EmailConfig, why string, stop *halt) {
	now := *e
	var err error
	if e.Reload != nil {
		now.Cfg, err = e.Reload()
	} else {
		now.Cfg, err = config.Load(e.ConfigPath)
	}
	if err != nil || now.Cfg == nil {
		return account, "", &halt{kind: "settings", text: "Outis can’t read its settings any more"}
	}
	current, err := now.Cfg.GetProfile(p.ID)
	if err != nil {
		return account, "", &halt{kind: "profile", text: fmt.Sprintf("profile %q no longer exists", p.ID)}
	}
	account = now.Cfg.EmailForProfile(current)
	switch {
	case !account.Configured():
		return account, "", &halt{kind: "settings", text: "the email account was removed"}
	case !sameAccount(e.Cfg.EmailForProfile(p), account):
		return account, "", &halt{kind: "settings", text: "the email account was changed"}
	case now.Cfg.IsManualSend():
		return account, "", &halt{kind: "settings", text: "Outis is now set to let you send mail yourself"}
	case now.Cfg.Options.DryRun:
		return account, "", &halt{kind: "settings", text: "options.dry_run is now on"}
	}
	if !ignoreLimit {
		limit := EffectiveDailyLimit(now.Cfg)
		sent, err := now.SentToday(current)
		if err != nil {
			return account, "", &halt{kind: "history", text: "Outis can’t read its history"}
		}
		if sent >= limit {
			return account, "", &halt{text: "daily limit", limit: limit}
		}
	}
	// left out already at the start means the person named it
	if excludedBy(now.Cfg, b) && !excludedBy(e.Cfg, b) {
		return account, "It was excluded in Settings meanwhile.", nil
	}
	if why, err = letters.LeftOut(now.Cfg, b); err != nil {
		return account, "", &halt{kind: "history", text: "Outis can’t read its history"}
	}
	return account, why, nil
}

// sameAccount leaves the password out: a new one is no other account.
func sameAccount(a, b config.EmailConfig) bool {
	return a.From == b.From && a.SMTP.Host == b.SMTP.Host && a.SMTP.Port == b.SMTP.Port && a.SMTP.Username == b.SMTP.Username &&
		a.SMTP.Auth == b.SMTP.Auth && a.SMTP.TLS() == b.SMTP.TLS()
}

func excludedBy(c *config.Config, b broker.Broker) bool {
	names := lowerSet(c.Options.ExcludedBrokers, false)
	return names[strings.ToLower(b.ID)] || names[strings.ToLower(b.Name)] ||
		lowerSet(c.SkippedCategories(nil, nil), true)[strings.ToLower(b.Category)] || !b.InRegions(broker.Set(c.Options.Regions))
}
