// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/justinjdev/outis/internal/template"
)

// sendEnv is a made-up Texan who sends through relay to three operators and two
// other brokers.
func sendEnv(t *testing.T, relay *smtptest.Relay) *Env {
	t.Helper()
	e := testEnv(t)
	if err := config.Update(e.ConfigPath, func(c *config.Config) error {
		c.Profiles[0].Country, c.Profiles[0].State = "US", "TX"
		c.Email = relay.Email("test@example.com")
		c.Options.Template = "tdpsa"
		c.Options.RateLimitMs = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return otherProcess(t, e)
}

// otherProcess is a second Env on the files of e, with its own history handle.
func otherProcess(t *testing.T, e *Env) *Env {
	t.Helper()
	other := load(t, e.ConfigPath)
	other.OS = OSSchedule{Installed: func() bool { return false }}
	for _, id := range broker.OperatorIDs[:3] {
		other.Brokers.Brokers = append(other.Brokers.Brokers, broker.Broker{ID: id, Name: id + " Inc", Email: "privacy@" + id + ".example", Region: "us", Category: "people-search"})
	}
	return other
}

func person(e *Env) config.NamedProfile { return e.Cfg.GetProfiles()[0] }

func letters(t *testing.T, e *Env) LetterList {
	t.Helper()
	l, err := e.Letters(person(e))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func rows(e *Env, ids ...string) (out []BrokerWithStatus) {
	for _, id := range ids {
		out = append(out, BrokerWithStatus{Broker: *e.Brokers.FindByID(id)})
	}
	return out
}

func send(t *testing.T, e *Env, job *Job, ids ...string) {
	t.Helper()
	to := rows(e, ids...)
	letters, err := (&Env{Cfg: e.Cfg}).FixLetters(config.NamedProfile{ID: job.ProfileID}, to)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := e.Cfg.GetProfile(job.ProfileID); err == nil {
		if fixed, err := e.FixLetters(p, to); err == nil { // a broken history is for runSend to find
			letters = fixed
		}
	}
	e.runSend(job, to, letters)
}

// run sends to ids without the steps before the job.
func run(t *testing.T, e *Env, profileID string, ignoreLimit bool, ids ...string) *Job {
	t.Helper()
	job, created := NewJobManager().CreateIfNoActive(len(ids), profileID)
	if !created {
		t.Fatal("no job")
	}
	job.IgnoreLimit = ignoreLimit
	send(t, e, job, ids...)
	return job
}

// Two processes send at once: whoever comes second finds the lock taken or the
// letters gone, and no company is written to twice.
func TestTwoProcessesWriteToEachCompanyOnce(t *testing.T) {
	relay := smtptest.Start(t)
	first := sendEnv(t, relay)
	envs := []*Env{first, otherProcess(t, first), otherProcess(t, first)}
	ids := broker.OperatorIDs[:3]
	shown := letters(t, first).Shown
	managers := make([]*JobManager, len(envs))
	started := make([]int, len(envs))
	var wg sync.WaitGroup
	for i, e := range envs {
		managers[i] = NewJobManager()
		wg.Go(func() {
			for range 20 {
				_, err := e.StartSend(person(e), ids, shown, managers[i])
				switch kind := refusal(err); {
				case err == nil:
					started[i]++
				case kind != Busy && kind != Changed:
					t.Errorf("process %d: %v", i, err)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	wg.Wait()
	for _, m := range managers {
		m.sends.Wait()
	}
	got := relay.Recipients()
	slices.Sort(got)
	if len(got) != 3 || len(slices.Compact(got)) != 3 || started[0]+started[1]+started[2] != 1 {
		t.Errorf("wrote to %v in %v sends", got, started)
	}
	_, err := envs[1].StartSend(person(first), ids, shown, managers[1])
	if refusal(err) != Changed || len(relay.Recipients()) != 3 {
		t.Errorf("a list from before the other send: %v", err)
	}
}

// Who is still due is worked out only once the lock is held.
func TestStartJobPicksUnderTheLock(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	jobs := NewJobManager()
	no := errors.New("no")
	_, err := e.StartJob(person(e), func() ([]BrokerWithStatus, error) {
		if release, ok, err := schedule.TryLock(e.DataDir); ok || err != nil {
			release()
			t.Error("picked without the lock")
		}
		return nil, no
	}, false, jobs)
	if !errors.Is(err, no) || jobs.GetActive("default") != nil {
		t.Errorf("err = %v", err)
	}
	release, err := e.Hold("default")
	if err != nil {
		t.Fatalf("the refusal kept the lock: %v", err)
	}
	picked := false
	pick := func() ([]BrokerWithStatus, error) { picked = true; return nil, nil }
	if _, err := e.StartJob(person(e), pick, false, jobs); refusal(err) != Busy || picked {
		t.Errorf("with the lock taken: %v, picked %v", err, picked)
	}
	release()
	e.DataDir += "/missing"
	if _, err := e.StartJob(person(e), pick, false, jobs); refusal(err) != Busy || picked {
		t.Errorf("a lock that can't be opened: %v", err)
	}
}

func TestStartSendRefusals(t *testing.T) {
	relay := smtptest.Start(t)
	base := sendEnv(t, relay)
	ids := broker.OperatorIDs[:2]
	shown := letters(t, base).Shown
	for _, c := range []struct {
		name   string
		change func(*config.Config)
		ids    []string
		kind   RefusalKind
		text   string
	}{
		{"by hand", func(c *config.Config) { c.Options.SendMode = "manual" }, ids, Blocked, "Nothing was sent. There is no email account to send from yet."},
		{"no account", func(c *config.Config) { c.Email = config.EmailConfig{} }, ids, Blocked, "Nothing was sent. There is no email account to send from yet."},
		{"dry run", func(c *config.Config) { c.Options.DryRun = true }, ids, Blocked, "Nothing was sent, because options.dry_run is on."},
		{"another state's law", func(c *config.Config) { c.Options.Template = "ccpa" }, ids, Blocked, "Nothing was sent. You live in Texas, but the letters cite another law."},
		{"nobody", nil, nil, Invalid, "Tick at least one company first."},
		{"someone else", nil, []string{"acme"}, Changed, "The letters changed"},
		{"another sender", func(c *config.Config) { c.Email.From = "other@example.com" }, ids, Changed, "The letters changed"},
		{"fewer details", func(c *config.Config) { c.Profiles[0].City = "Austin" }, ids, Changed, "The letters changed"},
	} {
		e := *base
		cfg := *base.Cfg
		cfg.Profiles = slices.Clone(cfg.Profiles)
		if c.change != nil {
			c.change(&cfg)
		}
		e.Cfg = &cfg
		_, err := e.StartSend(person(&e), c.ids, shown, NewJobManager())
		if refusal(err) != c.kind || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	none := *base
	none.Cfg = nil
	if _, err := none.StartSend(config.NamedProfile{}, ids, shown, NewJobManager()); refusal(err) != Blocked {
		t.Errorf("before setup: %v", err)
	}
	if _, err := none.Letters(config.NamedProfile{}); refusal(err) != Blocked {
		t.Errorf("letters before setup: %v", err)
	}
	_ = base.Store.Close()
	_, err := base.StartSend(person(base), ids, shown, NewJobManager())
	var r Refusal
	if !errors.As(err, &r) || r.Text != HistoryUnreadable {
		t.Errorf("unreadable history: %v", err)
	}
	if got := relay.Recipients(); len(got) != 0 {
		t.Errorf("wrote to %v", got)
	}
}

// The caller read the profile before somebody saved it.
func TestStartSendUsesTheProfileOfTheJob(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	old, shown := person(e), letters(t, e).Shown
	save(t, e, func(c *config.Config) { c.Profiles[0].Address = "1 Made-up Street" })
	if _, err := e.StartSend(old, broker.OperatorIDs[:1], shown, NewJobManager()); refusal(err) != Changed {
		t.Errorf("err = %v", err)
	}
}

// answeredByHand gives e a request of 40 days ago whose answer the person wrote
// back to, so a second whole letter must wait.
func answeredByHand(t *testing.T, e *Env, id string) {
	t.Helper()
	req := &history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Email: "privacy@" + id + ".example", Template: "tdpsa", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -40)}
	if err := e.Store.Add(req); err != nil {
		t.Fatal(err)
	}
	reply := &history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, EmailFrom: "help@" + id + ".example", EmailSubject: "Your request", EmailBody: "Hello.", ReceivedAt: time.Now().AddDate(0, 0, -2)}
	if err := errors.Join(
		e.Store.AddBrokerResponse(reply),
		e.Store.SaveAIReview(&history.AIReview{ResponseID: reply.ID, ProfileID: "default", BrokerID: id, BrokerName: id, RequestID: req.ID, Action: "wait", State: history.AISent}),
		e.Store.ClaimAIReply("default", id, fmt.Sprintf("draft:%d", reply.ID)),
	); err != nil {
		t.Fatal(err)
	}
}

// The list and its digest must leave out whoever StartSend does, or every
// approval would come back as changed.
func TestHeldCompaniesAreLeftOutEverywhere(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	held, free := broker.OperatorIDs[0], broker.OperatorIDs[1]
	before := letters(t, e).Shown
	answeredByHand(t, e, held)
	l := letters(t, e)
	if len(l.Ready) != 2 || len(l.Others) != 1 || l.Others[0].ID != held || !l.Others[0].Held || l.Shown == before {
		t.Fatalf("letters = %+v", l)
	}
	jobs := NewJobManager()
	if _, err := e.StartSend(person(e), []string{held}, l.Shown, jobs); refusal(err) != Changed {
		t.Errorf("a held company: %v", err)
	}
	if _, err := e.StartSend(person(e), []string{free}, l.Shown, jobs); err != nil {
		t.Errorf("the others: %v", err)
	}
	jobs.sends.Wait()
	if got := relay.Recipients(); !slices.Equal(got, []string{"privacy@" + free + ".example"}) {
		t.Errorf("wrote to %v", got)
	}
}

// answer stores a reply to the last request of id, as a scan does.
func answer(t *testing.T, e *Env, id string) *history.BrokerResponse {
	t.Helper()
	reply := &history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, EmailFrom: "help@" + id + ".example", EmailSubject: "Your request", EmailBody: "Hello.", ReceivedAt: time.Now()}
	if err := e.Store.AddBrokerResponse(reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

// A scan doesn't wait for a send, so an answer can come in between two letters.
// That company gets no letter, least of all another one than was approved.
func TestAnAnswerDuringASendLeavesTheCompanyOut(t *testing.T) {
	const answered, held, other = "not due a letter any more", "its reply is being handled", "this letter no longer fits"
	for _, c := range []struct {
		name    string
		happens func(t *testing.T, e *Env, id string) error
		why     string
	}{
		{"confirmed", func(t *testing.T, e *Env, id string) error {
			answer(t, e, id)
			return e.Store.UpdatePipelineStatus("default", id, history.PipelineConfirmed)
		}, answered},
		{"marked as sent by hand", func(_ *testing.T, e *Env, id string) error {
			return e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Email: "privacy@" + id + ".example", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now()})
		}, answered},
		{"an answer nobody has read yet", func(t *testing.T, e *Env, id string) error { answer(t, e, id); return nil }, other},
		{"the person wrote back", func(t *testing.T, e *Env, id string) error {
			reply := answer(t, e, id)
			recs, err := e.Store.LatestRequests("default")
			if err != nil {
				return err
			}
			req := recs[slices.IndexFunc(recs, func(r history.Record) bool { return r.BrokerID == id })]
			return errors.Join(
				e.Store.SaveAIReview(&history.AIReview{ResponseID: reply.ID, ProfileID: "default", BrokerID: id, BrokerName: id, RequestID: req.ID, Action: "wait", State: history.AISent}),
				e.Store.ClaimAIReply("default", id, fmt.Sprintf("draft:%d", reply.ID)))
		}, held},
	} {
		t.Run(c.name, func(t *testing.T) {
			relay := smtptest.Start(t)
			e := sendEnv(t, relay)
			held := slowly(t, e, relay)
			save(t, e, func(cfg *config.Config) {
				cfg.Profiles[0].Country, cfg.Profiles[0].State, cfg.Options.Template, cfg.Options.FollowUp = "DE", "", "gdpr", true
			})
			ids := broker.OperatorIDs[:3]
			for _, id := range ids {
				if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Email: "privacy@" + id + ".example", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -45)}); err != nil {
					t.Fatal(err)
				}
			}
			jobs := NewJobManager()
			job := sendAll(t, e, jobs)
			eventually(t, "the first letter is on its way", func() bool { return held.Connections.Load() == 1 })
			if err := c.happens(t, otherProcess(t, e), ids[1]); err != nil {
				t.Fatal(err)
			}
			held.Release()
			jobs.sends.Wait()
			if got, want := relay.Recipients(), []string{"privacy@" + ids[0] + ".example", "privacy@" + ids[2] + ".example"}; !slices.Equal(got, want) || job.Sent != 2 || job.Failed != 0 {
				t.Errorf("wrote to %v, job %+v", got, job)
			}
			if len(job.Skipped) != 1 || job.Skipped[0].Name != ids[1]+" Inc" || !strings.Contains(job.Skipped[0].Why, c.why) {
				t.Errorf("skipped = %+v", job.Skipped)
			}
			recs, err := e.Store.GetAllRequests("default")
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range recs {
				if time.Since(r.SentAt) < time.Hour && r.BrokerID != ids[1] && !history.IsFollowUp(r.Template) {
					t.Errorf("%s got %s", r.BrokerID, r.Template)
				}
			}
		})
	}
}

// The password may change during a send: the account is still the same.
func TestTheNextLetterUsesTheCurrentPassword(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	p, b := person(e), *e.Brokers.FindByID("acme")
	fixed, err := e.FixLetters(p, rows(e, "acme"))
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Update(e.ConfigPath, func(c *config.Config) error { c.Email.SMTP.Password = "a new made-up one"; return nil }); err != nil {
		t.Fatal(err)
	}
	account, why, halted := e.recheck(p, b, fixed, false)
	if why != "" || halted != nil {
		t.Fatalf("%q %+v", why, halted)
	}
	if got, err := config.Reveal(account.SMTP.Password); err != nil || got != "a new made-up one" {
		t.Errorf("password = %q, %v", got, err)
	}
}

// Stop lets the letter in hand go out and be recorded, and sends no other.
func TestStopFinishesTheLetterInHand(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	e.Cfg.Options.RateLimitMs = 60_000
	l := letters(t, e)
	jobs := NewJobManager()
	if !jobs.Stop(time.Second) {
		t.Error("nothing was running")
	}
	job, err := e.StartSend(person(e), broker.OperatorIDs[:3], l.Shown, jobs)
	if err != nil {
		t.Fatal(err)
	}
	for len(relay.Recipients()) == 0 {
		time.Sleep(time.Millisecond)
	}
	if !jobs.Stop(10 * time.Second) {
		t.Fatal("still sending")
	}
	recs, err := e.Store.GetAllRequests("default")
	if err != nil || len(recs) != 1 || recs[0].Status != history.StatusSent || len(relay.Data()) != 1 {
		t.Errorf("%d letters out, history %+v, %v", len(relay.Data()), recs, err)
	}
	if left := e.Store.UnrecordedSendsSince("broker", "default"); len(left) != 0 {
		t.Errorf("unrecorded = %v", left)
	}
	if job.GetStatus() != JobStatusCancelled {
		t.Errorf("job = %s", job.GetStatus())
	}
	release, err := e.Hold("default")
	if err != nil {
		t.Fatalf("the lock is still taken: %v", err)
	}
	release()
	if now := letters(t, e); len(now.Ready) != 2 {
		t.Errorf("%d still to write to, want 2", len(now.Ready))
	}
}

// Three consecutive auth failures mean the provider has locked the account:
// stop rather than burn through the rest of the list.
func TestSendStopsOnRepeatedAuthFailures(t *testing.T) {
	relay := smtptest.Start(t)
	relay.FailAuth()
	e := sendEnv(t, relay)
	job := run(t, e, "default", false, append(slices.Clone(broker.OperatorIDs[:3]), "acme")...)
	if job.GetStatus() != JobStatusCompleted || job.ErrorType != "auth" {
		t.Errorf("job status %s, errorType %q; want stopped for auth", job.GetStatus(), job.ErrorType)
	}
	if total, _, failed, _ := e.Store.GetStats("default"); total != 3 || failed != 3 {
		t.Errorf("attempts = %d (failed %d), want the 4th broker never tried", total, failed)
	}
}

// A job whose profile was deleted mid-flight stops without sending as
// another profile; a cancelled job sends nothing.
func TestSendDeletedProfileAndCancel(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	job := run(t, e, "deleted-profile", false, "acme")
	if job.GetStatus() != JobStatusCompleted || job.ErrorType != "profile" {
		t.Errorf("job status %s, errorType %q; want stopped for profile", job.GetStatus(), job.ErrorType)
	}
	cancelled, _ := NewJobManager().CreateIfNoActive(1, "default")
	cancelled.Cancel()
	send(t, e, cancelled, "acme")
	if got := relay.Recipients(); len(got) != 0 {
		t.Errorf("wrote to %v", got)
	}
}

// A template error skips the broker as failed without recording anything.
func TestSendTemplateError(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	e.Cfg.Options.Template = "nope"
	job := run(t, e, "default", false, "acme")
	if job.Failed != 1 || job.Sent != 0 {
		t.Errorf("job = %d sent, %d failed", job.Sent, job.Failed)
	}
	if total, _, _, _ := e.Store.GetStats("default"); total != 0 {
		t.Errorf("template error recorded %d rows", total)
	}
	if _, err := e.Letters(person(e)); err == nil || refusal(err) != "" {
		t.Errorf("letters = %v, want the error itself", err)
	}
}

// What went out in the last 24 hours counts, also when this job sent nothing.
func TestSendKeepsToTheDailyLimit(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	e.Cfg.Options.DailySendLimit = 2
	if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: "earlier", Email: "privacy@example.com", Status: history.StatusSent, SentAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if job := run(t, e, "default", false, "acme", "beta"); job.GetStatus() != JobStatusPaused || len(relay.Recipients()) != 1 {
		t.Fatalf("one left: %s, wrote to %v", job.GetStatus(), relay.Recipients())
	}
	if job := run(t, e, "default", false, "beta"); job.GetStatus() != JobStatusPaused || job.Sent+job.Failed != 0 || len(relay.Recipients()) != 1 {
		t.Fatalf("none left: %s, wrote to %v", job.GetStatus(), relay.Recipients())
	}
	e.Store = nil
	if job := run(t, e, "default", true, "acme", "beta"); job.GetStatus() != JobStatusCompleted || len(relay.Recipients()) != 3 {
		t.Errorf("ignoring the limit: %s, wrote to %v", job.GetStatus(), relay.Recipients())
	}
}

func TestSendStopsWhenTheHistoryCantBeRead(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	_ = e.Store.Close()
	if job := run(t, e, "default", true, "acme"); job.Error != HistoryUnreadable || len(relay.Recipients()) != 0 {
		t.Errorf("job error %q, wrote to %v", job.Error, relay.Recipients())
	}
}

func TestSetEveryone(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	p := person(e)
	v, err := e.Everyone(p)
	if err != nil || v.Total != 2 || v.Left != 2 || v.On || v.Automatic || len(v.Kinds) != 1 || v.Sample.Body == "" || len(v.Fields) == 0 {
		t.Fatalf("everyone = %+v, %v", v, err)
	}
	if err := e.SetEveryone(p, true, "stale"); refusal(err) != Changed || e.Cfg.Schedule.SendsFor(p.ID) {
		t.Errorf("a stale token: %v", err)
	}
	// another process changed the letters, and this one has not read the config since
	if err := config.Update(e.ConfigPath, func(c *config.Config) error { c.Email.From = "other@example.com"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.SetEveryone(p, true, v.Token); refusal(err) != Changed {
		t.Errorf("letters changed by another process: %v", err)
	}
	e = otherProcess(t, e)
	if v, err = e.Everyone(p); err != nil {
		t.Fatal(err)
	}
	if err := e.SetEveryone(p, true, v.Token); err != nil {
		t.Fatal(err)
	}
	if v, _ = e.Everyone(p); !v.On || !v.Automatic || !slices.Contains(e.Cfg.Options.NoticesSeen, SendGateID(p.ID)) {
		t.Errorf("after the start: %+v", v)
	}
	if err := e.SetEveryone(p, false, ""); err != nil || e.Cfg.Schedule.SendsFor(p.ID) {
		t.Errorf("after the stop: %v %+v", err, e.Cfg.Schedule)
	}
	if err := e.Update(func(c *config.Config) error { c.Options.DryRun = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.SetEveryone(p, true, v.Token); refusal(err) != Blocked {
		t.Errorf("in a dry run: %v", err)
	}
	if err := e.Update(func(c *config.Config) error { c.Options.DryRun = false; return nil }); err != nil {
		t.Fatal(err)
	}
	_ = e.Store.Close()
	if err := e.SetEveryone(p, true, v.Token); refusal(err) != Blocked || !strings.Contains(err.Error(), HistoryUnreadable) {
		t.Errorf("unreadable history: %v", err)
	}
	e.Brokers = &broker.BrokerDatabase{}
	if v, err := (&Env{Cfg: e.Cfg, Brokers: e.Brokers, OS: e.OS, Engine: &template.Engine{}}).Everyone(p); v != nil || err != nil {
		t.Errorf("an empty list: %v %v", v, err)
	}
}

// slowly sends through a relay that holds each letter until it is released.
func slowly(t *testing.T, e *Env, relay *smtptest.Relay) *smtptest.Held {
	t.Helper()
	h := relay.Hold(t)
	save(t, e, func(c *config.Config) { c.Email.SMTP.Port = h.Port })
	return h
}

func save(t *testing.T, e *Env, change func(*config.Config)) {
	t.Helper()
	if err := e.Update(func(c *config.Config) error { change(c); return nil }); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1000 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("still waiting until %s", what)
}

func sendAll(t *testing.T, e *Env, jobs *JobManager) *Job {
	t.Helper()
	job, err := e.StartSend(person(e), broker.OperatorIDs[:3], letters(t, e).Shown, jobs)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

// A cancelled job runs until its letter is recorded, so the count is right.
func TestCancelledJobIsStoppingUntilTheLetterIsRecorded(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	held := slowly(t, e, relay)
	jobs := NewJobManager()
	job := sendAll(t, e, jobs)
	eventually(t, "the first letter is on its way", func() bool { return held.Connections.Load() == 1 })
	job.Cancel()
	var stopping bool
	var sent int
	job.Locked(func() { stopping, sent = job.Stopping, job.Sent })
	if !stopping || job.GetStatus() != JobStatusRunning || jobs.GetActive("default") != job || sent != 0 {
		t.Errorf("in hand: stopping %v, %s, %d sent", stopping, job.GetStatus(), sent)
	}
	held.Release()
	jobs.sends.Wait()
	if job.Stopping || job.GetStatus() != JobStatusCancelled || job.Sent != 1 || len(relay.Data()) != 1 {
		t.Errorf("afterwards: %+v, %d out", job, len(relay.Data()))
	}
}

// What the settings say when a letter's turn comes counts, not what they said
// at the start.
func TestSettingsAreReadAgainBeforeEachLetter(t *testing.T) {
	second := broker.OperatorIDs[1]
	for _, c := range []struct {
		name    string
		change  func(*config.Config)
		sent    int
		status  JobStatus
		error   string
		skipped string
	}{
		{"dry run", func(c *config.Config) { c.Options.DryRun = true }, 1, JobStatusCompleted, "options.dry_run is now on. 2 not written to.", ""},
		{"by hand", func(c *config.Config) { c.Options.SendMode = "manual" }, 1, JobStatusCompleted, "send mail yourself. 2 not", ""},
		{"no such profile", func(c *config.Config) { c.Profiles[0].ID = "other" }, 1, JobStatusCompleted, "no longer exists", ""},
		{"a lower limit", func(c *config.Config) { c.Options.DailySendLimit = 1 }, 1, JobStatusPaused, "Daily limit of 1 emails reached. 2 brokers remaining.", ""},
		{"no account", func(c *config.Config) { c.Email = config.EmailConfig{} }, 1, JobStatusCompleted, "the email account was removed. 2 not written to.", ""},
		{"another sender", func(c *config.Config) { c.Email.From = "other@example.com" }, 1, JobStatusCompleted, "the email account was changed. 2 not written to.", ""},
		{"another server", func(c *config.Config) { c.Email.SMTP.Host = "localhost" }, 1, JobStatusCompleted, "the email account was changed. 2 not", ""},
		{"another user name", func(c *config.Config) { c.Email.SMTP.Username = "other" }, 1, JobStatusCompleted, "the email account was changed. 2 not", ""},
		{"an account of their own", func(c *config.Config) {
			c.Profiles[0].Mail = &config.MailConfig{Email: &config.EmailConfig{From: "own@example.com", SMTP: config.SMTPConfig{Host: "127.0.0.1", Port: 1}}}
		}, 1, JobStatusCompleted, "the email account was changed. 2 not", ""},
		{"one excluded", func(c *config.Config) { c.Options.ExcludedBrokers = []string{second} }, 2, JobStatusCompleted, "", second + " Inc"},
		{"its kind excluded", func(c *config.Config) { c.Options.ExcludedCategories = []string{"people-search"} }, 1, JobStatusCompleted, "", second + " Inc"},
		{"its region excluded", func(c *config.Config) { c.Options.Regions = []string{"eu"} }, 1, JobStatusCompleted, "", second + " Inc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			relay := smtptest.Start(t)
			e := sendEnv(t, relay)
			held := slowly(t, e, relay)
			jobs := NewJobManager()
			job := sendAll(t, e, jobs)
			eventually(t, "the first letter is on its way", func() bool { return held.Connections.Load() == 1 })
			if err := config.Update(e.ConfigPath, func(cfg *config.Config) error { c.change(cfg); return nil }); err != nil {
				t.Fatal(err)
			}
			held.Release()
			jobs.sends.Wait()
			if len(relay.Data()) != c.sent || job.Sent != c.sent || job.Failed != 0 || job.GetStatus() != c.status || !strings.Contains(job.Error, c.error) || c.error == "" && job.Error != "" {
				t.Errorf("%d out, job %+v", len(relay.Data()), job)
			}
			if c.skipped != "" && (len(job.Skipped) != 3-c.sent || job.Skipped[0].Name != c.skipped || !strings.Contains(job.Skipped[0].Why, "excluded")) || c.skipped == "" && len(job.Skipped) != 0 {
				t.Errorf("skipped = %+v", job.Skipped)
			}
		})
	}
}

// startLetter leaves what a killed process does: a start with no end.
func startLetter(t *testing.T, e *Env, id string) {
	t.Helper()
	if err := e.Store.StartSend(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id + " Inc", Email: "privacy@" + id + ".example", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedLettersAreNotOfferedAgain(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	before := letters(t, e).Shown
	startLetter(t, e, broker.OperatorIDs[0])
	l := letters(t, e)
	if len(l.Ready) != 2 || len(l.Others) != 1 || !l.Others[0].Interrupted || l.Others[0].Sending || l.Others[0].ID != broker.OperatorIDs[0] || l.Shown == before {
		t.Errorf("letters = %+v", l)
	}
}

// Only a letter nobody works on any more may have gone unnoticed.
func TestTheLetterBeingSentIsNotInterrupted(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	held := slowly(t, e, relay)
	jobs := NewJobManager()
	sendAll(t, e, jobs)
	eventually(t, "the first letter is on its way", func() bool { return held.Connections.Load() == 1 })
	for name, env := range map[string]*Env{"here": e, "from another process": otherProcess(t, e)} {
		l := letters(t, env)
		if len(l.Ready) != 2 || len(l.Others) != 1 || !l.Others[0].Sending || l.Others[0].Interrupted || !l.Others[0].Waiting {
			t.Errorf("%s: %+v", name, l.Others)
		}
	}
	held.Release()
	jobs.sends.Wait()
	if l := letters(t, e); len(l.Others) != 3 || l.Others[0].Sending || l.Others[0].Interrupted {
		t.Errorf("afterwards: %+v", l.Others)
	}
}

// A send under way now says nothing about a letter begun long before it.
func TestAnOldInterruptedLetterStaysSoDuringASend(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	id := broker.OperatorIDs[0]
	if err := e.Store.StartSend(&history.Record{ProfileID: "default", BrokerID: id, Email: "privacy@" + id + ".example", SentAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	release, err := e.Hold("default")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if l := letters(t, e); len(l.Others) != 1 || !l.Others[0].Interrupted || l.Others[0].Sending {
		t.Errorf("letters = %+v", l.Others)
	}
}

func TestEveryoneLeavesOutInterruptedCompanies(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	p := person(e)
	before, err := e.Everyone(p)
	if err != nil {
		t.Fatal(err)
	}
	startLetter(t, e, "acme")
	v, err := e.Everyone(p)
	if err != nil || v.Total != 2 || v.Left != 1 || v.Written != 0 || len(v.Letters) != 1 || len(v.Letters[0].Brokers) != 1 || v.Sample.ID != "beta" || !slices.Equal(v.MayHaveGone, []string{"Acme Data"}) || v.Token == before.Token {
		t.Errorf("everyone = %+v, %v", v, err)
	}
	release, err := e.Hold("default")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if v, err = e.Everyone(p); err != nil || v.Left != 1 || len(v.MayHaveGone) != 0 {
		t.Errorf("while it is being sent: %+v, %v", v, err)
	}
}

// Once its start is settled, an interrupted letter is a row of its own.
func TestUnconfirmedLettersAreNamedToo(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	for _, id := range []string{broker.OperatorIDs[0], "acme"} {
		if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Email: "privacy@" + id + ".example", Template: "tdpsa", Status: history.StatusUnconfirmed, SentAt: time.Now().Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if l := letters(t, e); len(l.Others) != 1 || !l.Others[0].Interrupted {
		t.Errorf("letters = %+v", l.Others)
	}
	if v, err := e.Everyone(person(e)); err != nil || v.Left != 1 || !slices.Equal(v.MayHaveGone, []string{"Acme Data"}) {
		t.Errorf("everyone = %+v, %v", v, err)
	}
}

func TestSendStopsWhenTheSettingsCantBeRead(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	held := slowly(t, e, relay)
	jobs := NewJobManager()
	job := sendAll(t, e, jobs)
	eventually(t, "the first letter is on its way", func() bool { return held.Connections.Load() == 1 })
	if err := os.WriteFile(e.ConfigPath, []byte("options: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	held.Release()
	jobs.sends.Wait()
	if len(relay.Data()) != 1 || !strings.Contains(job.Error, "can’t read its settings any more. 2 not written to.") {
		t.Errorf("%d out, job %+v", len(relay.Data()), job)
	}
}

func TestJobReportsWhoItSkipped(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	startLetter(t, e, "acme")
	job := run(t, e, "default", false, "acme", "beta")
	if job.GetStatus() != JobStatusCompleted || job.Sent != 1 || !slices.Equal(job.Skipped, []SkippedCompany{{"Acme Data", MayHaveGone}}) {
		t.Errorf("job = %+v", job)
	}
}

// A rate limit of 0 in the config means the default, never no pause.
func TestNoRateLimitMeansTheDefault(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	e.Cfg.Options.RateLimitMs = 0
	jobs := NewJobManager()
	sendAll(t, e, jobs)
	eventually(t, "the first letter is out", func() bool { return len(relay.Data()) == 1 })
	time.Sleep(300 * time.Millisecond)
	jobs.Stop(10 * time.Second)
	if n := len(relay.Data()); n != 1 {
		t.Errorf("%d letters in the first moments, want 1", n)
	}
}

// A letter that can't be recorded ends the job: the next would be lost too.
func TestSendStopsAfterAnUnrecordedLetter(t *testing.T) {
	relay := smtptest.Start(t)
	e := sendEnv(t, relay)
	db, err := sql.Open("sqlite", history.DBPathFor(e.ConfigPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER full BEFORE INSERT ON removal_requests BEGIN SELECT RAISE(ABORT, 'made-up: disk full'); END`); err != nil {
		t.Fatal(err)
	}
	ids := broker.OperatorIDs[:3]
	job := run(t, e, "default", false, ids...)
	if n := len(relay.Data()); n != 1 || job.ErrorType != "history" || !strings.Contains(job.Error, "don't resend it") {
		t.Errorf("%d out, job %+v", n, job)
	}
}

func TestStartJobLetsGoOfTheLockOnPanic(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	func() {
		defer func() { _ = recover() }()
		_, _ = e.StartJob(person(e), func() ([]BrokerWithStatus, error) { panic("made-up") }, false, NewJobManager())
	}()
	release, err := e.Hold("default")
	if err != nil {
		t.Fatalf("still taken: %v", err)
	}
	release()
}

// Starting turns automatic runs on for everybody they are set up to send for.
func TestEveryoneStartsOnlyForThisPerson(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*config.Config)
		os     bool
		want   string // empty: allowed
	}{
		{"nobody else", func(*config.Config) {}, false, ""},
		{"another profile would start again", func(c *config.Config) { c.Schedule.AllBrokers = []string{"spouse"} }, false, `"spouse"`},
		{"another profile is being written for already", func(c *config.Config) { c.Schedule.AllBrokers, c.Schedule.Enabled = []string{"spouse"}, true }, false, ""},
		{"by the computer's scheduler", func(c *config.Config) { c.Schedule.AllBrokers = []string{"spouse"} }, true, ""},
		{"the whole list for every profile", func(c *config.Config) { c.Schedule.SendRequests = true }, false, "Check my mailbox only"},
	} {
		e := sendEnv(t, smtptest.Start(t))
		e.OS.Installed = func() bool { return c.os }
		save(t, e, func(cfg *config.Config) {
			cfg.Profiles = append(slices.Clone(cfg.Profiles), config.NamedProfile{ID: "spouse", Profile: config.Profile{FirstName: "Other", LastName: "Person", Email: "other@example.com"}})
			c.change(cfg)
		})
		v, err := e.Everyone(person(e))
		if err != nil {
			t.Fatal(err)
		}
		was := e.Cfg.Schedule.Enabled
		err = e.SetEveryone(person(e), true, v.Token)
		if c.want == "" && err != nil || c.want != "" && (refusal(err) != Blocked || !strings.Contains(err.Error(), c.want) || e.Cfg.Schedule.Enabled != was) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// The runs do everything that is set up, for every profile.
func TestEveryoneSaysWhatElseStarts(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	p := person(e)
	before, err := e.Everyone(p)
	if err != nil || before.Also != (CycleWork{Requests: true}) {
		t.Fatalf("nothing else is set up: %+v, %v", before, err)
	}
	save(t, e, func(c *config.Config) {
		c.Inbox = config.InboxConfig{Enabled: true, Email: "a@example.org", Password: "made-up", Server: "127.0.0.1", Port: 1}
		c.AIReplies = config.AIReplies{On: true, APIKey: "made-up", Letters: []string{aireply.Digest("appeal")}}
		c.Options.FormReplyApproved = formreply.Digest()
	})
	if err := e.SetEveryone(p, true, before.Token); refusal(err) != Changed || e.Cfg.Schedule.Enabled {
		t.Errorf("a yes from before: %v", err)
	}
	want := CycleWork{Requests: true, Mailbox: true, AIReads: true, AILetters: true, FormReply: true, DailyEmail: true}
	v, err := e.Everyone(p)
	also, refused := e.OnlyStarts(e.Cfg, p.ID)
	if err != nil || refused != nil || v.Also != want || also != want {
		t.Errorf("also = %+v, %+v, %v %v", v.Also, also, err, refused)
	}
	e.OS.Installed = func() bool { return true }
	if v, err := e.Everyone(p); err != nil || v.Also != (CycleWork{}) {
		t.Errorf("with the runs on already: %+v, %v", v.Also, err)
	}
}

func TestStopEveryone(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	save(t, e, func(c *config.Config) {
		c.Schedule.Enabled, c.Schedule.SendRequests, c.Schedule.AllBrokers = true, true, []string{"default", "spouse"}
	})
	if err := e.Store.CreateBatchApproval(history.BatchApproval{PlanID: "p", ProfileID: "default", Digest: "d", Preview: `{"ask":{"kind":"everyone"}}`, ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(e.Store.ApproveBatch("p", "web"), e.SetEveryone(person(e), false, "")); err != nil {
		t.Fatal(err)
	}
	if s := e.Cfg.Schedule; s.SendRequests || s.SendsFor("default") || !s.SendsFor("spouse") || !s.Enabled {
		t.Errorf("schedule = %+v", s)
	}
	if _, err := e.Store.ApprovedFor("default", "d"); !errors.Is(err, history.ErrNoPendingApproval) {
		t.Errorf("the unused approval still counts: %v", err)
	}
}

func TestEveryoneShowsEachDifferentLetter(t *testing.T) {
	e := sendEnv(t, smtptest.Start(t))
	save(t, e, func(c *config.Config) { c.Options.AIProviders = true })
	e.Brokers.Brokers = append([]broker.Broker{{ID: "ai", Name: "Made-up AI", Email: "privacy@ai.example", Region: "global", Category: "ai-provider"}}, e.Brokers.Brokers...)
	v, err := e.Everyone(person(e))
	if err != nil || len(v.Letters) != 2 {
		t.Fatalf("letters = %+v, %v", v, err)
	}
	common, ai := v.Letters[0], v.Letters[1]
	if len(common.Brokers) != 2 || v.Sample.ID != common.ID || len(ai.Brokers) != 1 || ai.Brokers[0].ID != "ai" || !strings.Contains(ai.Subject, "AI Services") || ai.Body == common.Body {
		t.Errorf("letters = %+v", v.Letters)
	}
}

// Someone may write again before the wait is over, with or without follow-ups.
// An answer since the start still leaves the company out.
func TestAnAnswerLeavesOutACompanyThatWasNotDue(t *testing.T) {
	for _, stage := range []history.PipelineStatus{history.PipelineConfirmed, history.PipelineRejected} {
		relay := smtptest.Start(t)
		e := sendEnv(t, relay)
		id := broker.OperatorIDs[0]
		if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Email: "privacy@" + id + ".example", Template: "ccpa", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -3)}); err != nil {
			t.Fatal(err)
		}
		b := broker.Broker{ID: id, Name: id, Email: "privacy@" + id + ".example"}
		fixed, err := e.FixLetters(person(e), []BrokerWithStatus{{Broker: b, Waiting: true}})
		if err != nil {
			t.Fatal(err)
		}
		if why, err := fixed.LeftOut(e.Cfg, b); why != "" || err != nil {
			t.Fatalf("left out with nothing new: %q, %v", why, err)
		}
		if err := e.Store.UpdatePipelineStatus("default", id, stage); err != nil {
			t.Fatal(err)
		}
		if why, err := fixed.LeftOut(e.Cfg, b); why == "" || err != nil {
			t.Errorf("%s: still written to (%v)", stage, err)
		}
	}
}

// An answer proves that the letter arrived.
func TestAnAnsweredLetterIsNotInDoubt(t *testing.T) {
	for stage, want := range map[string]bool{"": true, string(history.PipelineEmailSent): true, string(history.PipelineConfirmed): false, string(history.PipelineRejected): false} {
		b := BrokerWithStatus{Waiting: true, Status: string(history.StatusUnconfirmed), Stage: history.PipelineStatus(stage)}
		if got := mayHaveGone(b); got != want {
			t.Errorf("stage %q: in doubt = %v", stage, got)
		}
	}
}
