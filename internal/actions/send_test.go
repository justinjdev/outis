// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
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

// run sends to ids without the steps before the job.
func run(t *testing.T, e *Env, profileID string, ignoreLimit bool, ids ...string) *Job {
	t.Helper()
	job, created := NewJobManager().CreateIfNoActive(len(ids), profileID)
	if !created {
		t.Fatal("no job")
	}
	job.IgnoreLimit = ignoreLimit
	e.runSend(job, rows(e, ids...))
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
	job := run(t, e, "default", false, "acme", "acme", "acme", "acme")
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
	e.runSend(cancelled, rows(e, "acme"))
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
