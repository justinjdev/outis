// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// lettersSamples are the sample arguments TestInputSchemasAcceptSamples checks.
var lettersSamples = toolSamples{
	good: map[string][]m{
		"get_letters":  {{}},
		"send_letters": {{}, {"broker_ids": []string{"intelius"}}, {"stop": true}},
		"set_everyone": {{"on": true}, {"on": true, "use_scheduler": true}, {"on": false}},
	},
	bad: map[string][]m{
		"send_letters": {{"broker_ids": "intelius"}, {"all": true}},
		"set_everyone": {{}, {"on": "yes"}},
	},
	shown: map[string]func(*testing.T){
		"send_letters": func(t *testing.T) {
			s := lettersService(t, smtptest.Start(t))
			ids := broker.OperatorIDs
			checkArgumentsShown(t, s.planLetters, sendLettersInput{BrokerIDs: ids[:1]}, map[string]sendLettersInput{"broker_ids": {BrokerIDs: ids[1:2]}},
				map[string]string{"stop": "a stop never gets to the question, see TestStoppingNeedsNoApproval"})
		},
		"set_everyone": func(t *testing.T) {
			s := lettersService(t, smtptest.Start(t))
			fakeOSJob(t, nil)
			checkArgumentsShown(t, s.planWithOS(t, noScheduler()), setEveryoneInput{On: true}, map[string]setEveryoneInput{"use_scheduler": {On: true, UseScheduler: true}},
				map[string]string{"on": "false never gets to the question, see TestStoppingNeedsNoApproval"})
		},
	},
}

// lettersService works for a made-up Texan, with three operators and two other
// brokers, and sends through relay.
func lettersService(t *testing.T, relay *smtptest.Relay) *Service {
	t.Helper()
	s := smtpService(t, relay)
	db := &broker.BrokerDatabase{Brokers: []broker.Broker{
		{ID: "acme", Name: "Acme Data", Email: "privacy@acme.example", Region: "us", Category: "marketing"},
		{ID: "globex", Name: "Globex", Email: "privacy@globex.example", Region: "us", Category: "marketing"},
	}}
	for _, id := range broker.OperatorIDs[:3] {
		db.Brokers = append(db.Brokers, broker.Broker{ID: id, Name: id + " Inc", Email: "privacy@" + id + ".example", Region: "us", Category: "people-search"})
	}
	s.opts.BrokerPath = filepath.Join(t.TempDir(), "brokers.yaml")
	if err := db.Save(s.opts.BrokerPath); err != nil {
		t.Fatal(err)
	}
	changeConfig(t, s, func(c *config.Config) {
		c.Profiles[0].Country, c.Profiles[0].State = "US", "TX"
		c.Options.Template, c.Options.RateLimitMs, c.Options.BrokerFile = "tdpsa", 1, ""
	})
	return s
}

func changeConfig(t *testing.T, s *Service, change func(*config.Config)) {
	t.Helper()
	if err := config.Update(s.opts.ConfigPath, func(c *config.Config) error { change(c); return nil }); err != nil {
		t.Fatal(err)
	}
}

// fakeOSJob lets a test binary be scheduled, or fails with err.
func fakeOSJob(t *testing.T, err error) {
	t.Helper()
	job, supported := newOSJob, osSupported
	t.Cleanup(func() { newOSJob, osSupported = job, supported })
	newOSJob = func(c *config.Config, path string) (schedule.Job, error) {
		if !c.Schedule.Sends() {
			t.Error("scheduled before writing to everyone was on")
		}
		return schedule.Job{ConfigPath: path}, err
	}
	osSupported = func() bool { return true }
}

func noScheduler() actions.OSSchedule {
	return actions.OSSchedule{Installed: func() bool { return false }}
}

func (s *Service) planWithOS(t *testing.T, os actions.OSSchedule) planFunc[setEveryoneInput] {
	return func(_ context.Context, in setEveryoneInput) (ask, func(context.Context) (map[string]any, error), error) {
		e, p, err := s.env()
		if err != nil {
			t.Fatal(err)
		}
		e.OS = os
		return s.planEveryoneIn(e, p, in)
	}
}

// boxes connects a client that answers each box with answer, and returns the
// texts shown.
func boxes(t *testing.T, s *Service, answer func() string) (*mcp.ClientSession, *[]string) {
	t.Helper()
	var shown []string
	cs := connect(t, s, "", &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		shown = append(shown, r.Params.Message)
		return choose(answer())()
	}})
	return cs, &shown
}

// callTool returns the result, and the text of an error result.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args any) (m, string) {
	t.Helper()
	r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		b, _ := json.Marshal(r.Content)
		return nil, string(b)
	}
	out, _ := r.StructuredContent.(map[string]any)
	return out, ""
}

func waitForSend(t *testing.T, s *Service) *actions.Job {
	t.Helper()
	for range 1000 {
		if job := s.jobs.Latest("alice"); job != nil && job.GetStatus() != actions.JobStatusRunning {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still sending after 10 seconds")
	return nil
}

func TestSendLettersAsksAndSends(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	cs, shown := boxes(t, s, func() string {
		rows := pendingRows(t, s)
		if len(rows) != 1 {
			t.Fatalf("%d waiting", len(rows))
		}
		for _, id := range broker.OperatorIDs[:3] { // the page has it all
			for _, want := range []string{id + " Inc", "privacy@" + id + ".example", "Dear " + id + " Inc privacy team,"} {
				if !strings.Contains(rows[0].Preview, want) {
					t.Errorf("the page lacks %q", want)
				}
			}
		}
		if len(relay.Recipients()) != 0 {
			t.Error("sent before the yes")
		}
		return "Send"
	})

	out, problem := callTool(t, cs, "get_letters", nil)
	if problem != "" || len(out["letters"].([]any)) != 3 || out["blocked"] != nil || out["sending"] != nil || out["everyone"].(m)["left"] != json.Number("2") {
		t.Fatalf("get_letters = %v %s", out, problem)
	}
	out, problem = callTool(t, cs, "send_letters", nil)
	if problem != "" || out["started"] != true || out["total"] != json.Number("3") {
		t.Fatalf("send_letters = %v %s", out, problem)
	}
	if len(*shown) != 1 {
		t.Fatalf("%d boxes", len(*shown))
	}
	for _, want := range []string{"How many: 3.", "Companies: 3, listed in Outis.", "Your details shared: First Name, Last Name, Email Address", `From: "alice@example.com"`, "cannot be recalled"} {
		if !strings.Contains((*shown)[0], want) {
			t.Errorf("the box lacks %q: %s", want, (*shown)[0])
		}
	}
	waitForSend(t, s)
	if got := relay.Recipients(); len(got) != 3 {
		t.Errorf("wrote to %v", got)
	}
	out, _ = callTool(t, cs, "get_letters", nil)
	if len(out["letters"].([]any)) != 0 || len(out["others"].([]any)) != 3 || out["sent_today"] != json.Number("3") || out["sending"].(m)["sent"] != json.Number("3") {
		t.Errorf("afterwards: %v", out)
	}
	if _, problem = callTool(t, cs, "send_letters", nil); !strings.Contains(problem, "No company is due a letter now") || len(*shown) != 1 {
		t.Errorf("again: %s", problem)
	}
}

// A yes counts only for the letters the person saw.
func TestChangedLettersAreAskedAboutAgain(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	changed := false
	cs, shown := boxes(t, s, func() string {
		if !changed {
			changed = true
			changeConfig(t, s, func(c *config.Config) { c.Profiles[0].LastName = "Changed" })
		}
		return "Send"
	})
	out, problem := callTool(t, cs, "send_letters", nil)
	if problem != "" || out["waiting"] != true || out["started"] != nil || len(relay.Recipients()) != 0 || s.jobs.Latest("alice") != nil {
		t.Fatalf("after the change: %v %s, wrote to %v", out, problem, relay.Recipients())
	}
	out, problem = callTool(t, cs, "send_letters", nil)
	if problem != "" || out["started"] != true || len(*shown) != 2 {
		t.Fatalf("asked again: %v %s, %d boxes", out, problem, len(*shown))
	}
	waitForSend(t, s)
	for _, letter := range relay.Data() {
		if !strings.Contains(letter, "Changed") {
			t.Error("sent a letter nobody saw")
		}
	}
}

// Another process may send between the last check and the lock.
func TestSendLettersChecksAgainWhenItActs(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	_, act, err := s.planLetters(context.Background(), sendLettersInput{})
	if err != nil {
		t.Fatal(err)
	}
	id := broker.OperatorIDs[0]
	if err := s.store.Add(&history.Record{ProfileID: "alice", BrokerID: id, Email: "privacy@" + id + ".example", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := act(context.Background()); !isRefusal(err, actions.Changed) || !strings.Contains(err.Error(), "Call send_letters again") || len(relay.Recipients()) != 0 {
		t.Errorf("err = %v, wrote to %v", err, relay.Recipients())
	}

	// another process is sending: seen when acting, not by taking its lock
	_, act, err = s.planLetters(context.Background(), sendLettersInput{})
	if err != nil {
		t.Fatal(err)
	}
	release, ok, err := schedule.TryLock(filepath.Dir(s.opts.ConfigPath))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer release()
	if _, _, err := s.planLetters(context.Background(), sendLettersInput{}); err != nil {
		t.Errorf("planning took the lock: %v", err)
	}
	if _, err := act(context.Background()); !isRefusal(err, actions.Busy) {
		t.Errorf("while another process sends: %v", err)
	}
}

// A service with sends of its own closes while a letter is on its way: that one
// is sent and recorded, and the rest wait for a new yes.
func TestCloseFinishesTheLetterInHand(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	held := relay.Hold(t)
	changeConfig(t, s, func(c *config.Config) { c.Email.SMTP.Port = held.Port })
	cs, _ := boxes(t, s, func() string { return "Send" })
	if out, problem := callTool(t, cs, "send_letters", nil); out["started"] != true {
		t.Fatalf("send_letters = %v %s", out, problem)
	}
	for held.Connections.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	// a tool call still running must not hold up the stop
	s.mu.Lock()
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	job := s.jobs.Latest("alice")
	stops := func() (stops bool) { job.Locked(func() { stops = job.Stopping }); return stops }
	for i := 0; i < 500 && !stops(); i++ {
		time.Sleep(time.Millisecond)
	}
	if !stops() {
		t.Error("closing waits for the tool call before it stops the send")
	}
	s.mu.Unlock()
	select {
	case err := <-closed:
		t.Fatalf("closed with a letter in hand: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	held.Release()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if n := len(relay.Data()); n != 1 {
		t.Errorf("%d letters out, want 1", n)
	}

	again, err := New(s.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	recs, err := again.store.GetAllRequests("alice")
	if err != nil || len(recs) != 1 || recs[0].Status != history.StatusSent || len(again.store.UnrecordedSendsSince("broker", "alice")) != 0 {
		t.Errorf("history = %+v, %v", recs, err)
	}
	a, _, err := again.planLetters(context.Background(), sendLettersInput{})
	if err != nil || a.Count != 2 || len(pendingRows(t, again)) != 0 {
		t.Errorf("still to ask about: %+v, %v", a, err)
	}
	if n := held.Connections.Load(); n != 1 {
		t.Errorf("%d connections", n)
	}
}

func TestStoppingNeedsNoApproval(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	changeConfig(t, s, func(c *config.Config) { c.Options.RateLimitMs = 60_000 })
	cs, shown := boxes(t, s, func() string { return "Send" })
	if out, problem := callTool(t, cs, "send_letters", m{"stop": true}); problem != "" || out["stopped"] != nil {
		t.Errorf("nothing to stop: %v %s", out, problem)
	}
	callTool(t, cs, "send_letters", nil)
	for len(relay.Data()) == 0 {
		time.Sleep(time.Millisecond)
	}
	if out, problem := callTool(t, cs, "send_letters", m{"stop": true}); problem != "" || out["stopped"] != true {
		t.Errorf("stop: %v %s", out, problem)
	}
	if job := waitForSend(t, s); job.GetStatus() != actions.JobStatusCancelled {
		t.Errorf("job = %s", job.GetStatus())
	}

	changeConfig(t, s, func(c *config.Config) { c.Schedule.AllBrokers = []string{"alice"}; c.Schedule.Enabled = true })
	if out, problem := callTool(t, cs, "set_everyone", m{"on": false}); problem != "" || out["on"] != false {
		t.Errorf("stop everyone: %v %s", out, problem)
	}
	if cfg, err := config.Load(s.opts.ConfigPath); err != nil || cfg.Schedule.SendsFor("alice") {
		t.Errorf("still on: %v", err)
	}
	if len(*shown) != 1 || len(pendingRows(t, s)) != 0 {
		t.Errorf("%d boxes, %d waiting", len(*shown), len(pendingRows(t, s)))
	}
}

func TestLettersRefusals(t *testing.T) {
	relay := smtptest.Start(t)
	for _, c := range []struct {
		name           string
		change         func(*config.Config)
		letters, every string // "" when it is allowed
	}{
		{"by hand", func(c *config.Config) { c.Options.SendMode = "manual" }, "Nothing was sent. There is no email account to send from yet.", "no email account to send from yet."},
		{"no account", func(c *config.Config) { c.Email = config.EmailConfig{} }, "Nothing was sent. There is no email account to send from yet.", "no email account to send from yet."},
		{"dry run", func(c *config.Config) { c.Options.DryRun = true }, "Nothing was sent, because options.dry_run is on.", "options.dry_run is on."},
		{"another state's law", func(c *config.Config) { c.Options.Template = "ccpa" }, "You live in Texas, but the letters cite another law.", "cite another law."},
		{"outside the US", func(c *config.Config) {
			c.Profiles[0].Country, c.Profiles[0].State, c.Options.Template = "NO", "", "gdpr"
			c.Options.Regions = []string{"us"}
		}, "These companies mostly hold records on people in the United States.", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := lettersService(t, relay)
			changeConfig(t, s, c.change)
			if _, _, err := s.planLetters(context.Background(), sendLettersInput{}); !isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), c.letters) {
				t.Errorf("send_letters: %v", err)
			}
			_, _, err := s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true})
			if c.every != "" && (!isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), c.every)) {
				t.Errorf("set_everyone: %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "United States") {
				t.Errorf("set_everyone is for every country: %v", err)
			}
		})
	}

	s := lettersService(t, relay)
	if _, _, err := s.planLetters(context.Background(), sendLettersInput{BrokerIDs: []string{"acme"}}); !isRefusal(err, actions.Invalid) || !strings.Contains(err.Error(), `"acme"`) {
		t.Errorf("not one of these companies: %v", err)
	}
	changeConfig(t, s, func(c *config.Config) { c.Options.DailySendLimit = 1 })
	a, _, err := s.planLetters(context.Background(), sendLettersInput{})
	if err != nil || !slices.ContainsFunc(a.Notes, func(n string) bool { return strings.Contains(n, "lets 1 go out now") }) {
		t.Errorf("more letters than the limit: %v, %v", a.Notes, err)
	}
	if err := s.store.Add(&history.Record{ProfileID: "alice", BrokerID: "acme", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.planLetters(context.Background(), sendLettersInput{}); !isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), "Daily limit of 1 emails reached.") {
		t.Errorf("limit reached: %v", err)
	}
	if len(relay.Recipients()) != 0 {
		t.Errorf("wrote to %v", relay.Recipients())
	}
}

// A locked mail password would fail each letter only after noting its start,
// which leaves the company marked as uncertain.
func TestLockedPasswordSendsNothing(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	t.Cleanup(func() { config.SetPassphrase("") })
	if err := config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		c.Email.SMTP.Password = "made-up"
		return c.SetPassphraseProtection("a made-up passphrase")
	}); err != nil {
		t.Fatal(err)
	}
	config.SetPassphrase("")
	_, _, every := s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true})
	_, _, letters := s.planLetters(context.Background(), sendLettersInput{})
	for name, err := range map[string]error{"send_letters": letters, "set_everyone": every} {
		if !isRefusal(err, actions.Locked) || !strings.Contains(err.Error(), `open_page with page "unlock"`) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// locked only after the question was worked out
	e, p, err := s.env()
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.Letters(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartSend(p, broker.OperatorIDs[:3], list.Shown, s.jobs); !isRefusal(err, actions.Locked) {
		t.Errorf("StartSend: %v", err)
	}
	recs, err := s.store.GetAllRequests("alice")
	if err != nil || len(recs) != 0 || len(s.store.UnrecordedSendsSince("broker", "alice")) != 0 || len(pendingRows(t, s)) != 0 || s.jobs.Latest("alice") != nil || len(relay.Recipients()) != 0 {
		t.Errorf("something was noted or sent: %+v, %v", recs, err)
	}
	for _, id := range broker.OperatorIDs[:3] {
		if got, err := s.store.GetAutomationAttempts("alice", "send:"+id); err != nil || len(got) != 0 {
			t.Errorf("%s was claimed: %v %v", id, got, err)
		}
	}
}

func TestDemoSendsNoLetters(t *testing.T) {
	s, cleanup, err := NewDemo(true, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	defer func() { _ = s.Close() }()
	relay := smtptest.Start(t) // even with an account
	changeConfig(t, s, func(c *config.Config) { c.Email = relay.Email("demo@example.invalid"); c.Options.SendMode = "smtp" })
	cs, shown := boxes(t, s, func() string { return "Send" })
	for name, args := range map[string]any{"send_letters": nil, "set_everyone": m{"on": true, "use_scheduler": true}} {
		if _, problem := callTool(t, cs, name, args); !strings.Contains(problem, "The demo does not send email.") {
			t.Errorf("%s: %s", name, problem)
		}
	}
	if out, problem := callTool(t, cs, "get_letters", nil); problem != "" || !strings.Contains(out["blocked"].(string), "The demo") {
		t.Errorf("get_letters: %v %s", out, problem)
	}
	if len(*shown) != 0 || len(relay.Recipients()) != 0 {
		t.Errorf("%d boxes, wrote to %v", len(*shown), relay.Recipients())
	}
}

func TestLettersBeforeSetup(t *testing.T) {
	s := testService(t)
	s.opts.ConfigPath = filepath.Join(t.TempDir(), "config.yaml")
	s.opts.ProfileID = ""
	_, err := s.getLetters(context.Background(), emptyInput{})
	_, _, err2 := s.planLetters(context.Background(), sendLettersInput{})
	_, _, err3 := s.planEveryone(context.Background(), setEveryoneInput{On: true})
	_, err4 := s.stopEveryone()
	for _, err := range []error{err, err2, err3, err4} {
		if !isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), "Finish setup first.") {
			t.Errorf("before setup: %v", err)
		}
	}
}

func TestSetEveryoneOffersTheComputersScheduler(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	fakeOSJob(t, nil)
	var installed *schedule.Job
	osFails := errors.New("launchctl said no")
	os := actions.OSSchedule{
		Installed: func() bool { return installed != nil },
		Install: func(j schedule.Job) error {
			if osFails != nil {
				return osFails
			}
			installed = &j
			return nil
		},
	}
	call := func(in setEveryoneInput) (map[string]any, error) {
		t.Helper()
		for range 2 { // the page flow: wait, approve, call again
			_, out, err := approveAndRun(context.Background(), s, "set_everyone", in, in, boxCall{}, s.planWithOS(t, os))
			if _, waits := errors.AsType[*refusal](err); !waits {
				return out, err
			}
			if installed != nil {
				t.Error("installed before the yes")
			}
			approveAllPending(t, s)
		}
		t.Fatal("still waiting after the approval")
		return nil, nil
	}

	// get_progress finds the companies by these exact names
	l, _, err := s.planLetters(context.Background(), sendLettersInput{BrokerIDs: broker.OperatorIDs[:1]})
	if err != nil || l.Count != 1 || !slices.Equal(l.Companies, []string{broker.OperatorIDs[0] + " Inc"}) {
		t.Errorf("letters question = %+v, %v", l, err)
	}
	a, _, err := s.planWithOS(t, os)(context.Background(), setEveryoneInput{On: true})
	if err != nil || a.Count != 2 || !slices.Equal(a.Companies, []string{"Acme Data", "Globex"}) || len(a.Details) == 0 || a.page["emails"].([]emailDraft)[0].Body == "" {
		t.Fatalf("question = %+v, %v", a, err)
	}
	out, err := call(setEveryoneInput{On: true})
	if err != nil || out["on"] != true || out["offer_scheduler"] != true || out["scheduled"] != false || installed != nil {
		t.Fatalf("without a scheduler: %v, %v", out, err)
	}
	if _, err := call(setEveryoneInput{On: true}); !isRefusal(err, actions.Blocked) {
		t.Errorf("already on: %v", err)
	}
	a, _, err = s.planWithOS(t, os)(context.Background(), setEveryoneInput{On: true, UseScheduler: true})
	if err != nil || !slices.Contains(a.Notes, "This computer's own scheduler will start the runs, also when Outis is closed.") {
		t.Errorf("the question doesn't name the scheduler: %v, %v", a.Notes, err)
	}
	out, err = call(setEveryoneInput{On: true, UseScheduler: true})
	if err != nil || out["scheduled"] != false || !strings.Contains(out["note"].(string), osFails.Error()) {
		t.Errorf("a scheduler that fails: %v, %v", out, err)
	}
	osFails = nil
	out, err = call(setEveryoneInput{On: true, UseScheduler: true})
	if err != nil || out["scheduled"] != true || installed == nil || installed.ConfigPath != s.opts.ConfigPath {
		t.Errorf("the offer taken: %v, %v, %+v", out, err, installed)
	}
	if cfg, err := config.Load(s.opts.ConfigPath); err != nil || !cfg.Schedule.SendsFor("alice") || cfg.Schedule.SendsFor("bob") {
		t.Errorf("saved schedule: %v", err)
	}
	if len(relay.Recipients()) != 0 {
		t.Error("this process sent something itself")
	}

	installed = nil
	fakeOSJob(t, errors.New("a made-up reason"))
	if _, err := call(setEveryoneInput{On: true, UseScheduler: true}); !isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), "a made-up reason") {
		t.Errorf("can't be scheduled: %v", err)
	}
}

// pageCall is a tool call by a client without boxes.
func pageCall[I any](s *Service, tool string, in I, plan planFunc[I]) (map[string]any, error) {
	_, out, err := approveAndRun(context.Background(), s, tool, in, in, boxCall{}, plan)
	return out, err
}

func waits(err error) bool {
	_, ok := errors.AsType[*refusal](err)
	return ok
}

// Approved on the page, then stopped: the yes is gone.
func TestStopTakesBackAnUnusedYes(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	letters := func() error { _, err := pageCall(s, "send_letters", sendLettersInput{}, s.planLetters); return err }
	every := func() error {
		_, err := pageCall(s, "set_everyone", setEveryoneInput{On: true}, s.planWithOS(t, noScheduler()))
		return err
	}
	if !waits(letters()) || !waits(every()) {
		t.Fatal("not asked")
	}
	approveAllPending(t, s)
	if _, err := s.stopLetters(); err != nil {
		t.Fatal(err)
	}
	if err := letters(); !waits(err) {
		t.Errorf("send_letters used the old yes: %v", err)
	}
	if _, err := s.stopEveryone(); err != nil {
		t.Fatal(err)
	}
	if err := every(); !waits(err) {
		t.Errorf("set_everyone used the old yes: %v", err)
	}
	if len(relay.Recipients()) != 0 {
		t.Errorf("wrote to %v", relay.Recipients())
	}
}

// Who stops a send has not said no to the next one.
func TestAskingAgainAfterAStopShowsTheBox(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersService(t, relay)
	changeConfig(t, s, func(c *config.Config) { c.Options.RateLimitMs = 60_000 })
	if _, err := pageCall(s, "send_letters", sendLettersInput{}, s.planLetters); !waits(err) {
		t.Fatalf("not asked: %v", err)
	}
	approveAllPending(t, s)
	if _, err := s.stopLetters(); err != nil {
		t.Fatal(err)
	}
	cs, shown := boxes(t, s, func() string { return "Send" })
	if out, problem := callTool(t, cs, "send_letters", nil); problem != "" || out["started"] != true || out["declined"] != nil || len(*shown) != 1 {
		t.Errorf("after the stop: %v %s, %d boxes", out, problem, len(*shown))
	}
}

// The running Outis has one job manager for its pages and every chat.
func TestStopLeavesOtherProfilesAlone(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	mine, _ := s.jobs.CreateIfNoActive(1, "alice")
	other, _ := s.jobs.CreateIfNoActive(1, "bob")
	if out, err := s.stopLetters(); err != nil || out["stopped"] != true {
		t.Errorf("stop: %v, %v", out, err)
	}
	if mine.GetStatus() != actions.JobStatusCancelled || other.GetStatus() != actions.JobStatusRunning {
		t.Errorf("mine %s, the other %s", mine.GetStatus(), other.GetStatus())
	}
}

// Whose send to stop can't be told: everybody else's goes on.
func TestStopWithoutAProfileStopsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(*Service) error
		want  string
	}{
		"several profiles": {func(s *Service) error { s.opts.ProfileID = ""; return nil }, "alice"},
		"a broken config":  {func(s *Service) error { return os.WriteFile(s.opts.ConfigPath, []byte("options: ["), 0o600) }, "parse"},
	} {
		s := lettersService(t, smtptest.Start(t))
		a, _ := s.jobs.CreateIfNoActive(1, "alice")
		b, _ := s.jobs.CreateIfNoActive(1, "bob")
		if err := c.spoil(s); err != nil {
			t.Fatal(err)
		}
		_, err := s.stopLetters()
		if err == nil || !strings.Contains(err.Error(), "Nothing was stopped.") || !strings.Contains(err.Error(), "--profile") || !strings.Contains(err.Error(), "Letters page") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if a.GetStatus() != actions.JobStatusRunning || b.GetStatus() != actions.JobStatusRunning {
			t.Errorf("%s: alice %s, bob %s", name, a.GetStatus(), b.GetStatus())
		}
	}
}

func TestSetEveryoneNamesWhatElseStarts(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	ask := func() []string {
		a, _, err := s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true})
		if err != nil {
			t.Fatal(err)
		}
		return a.Notes
	}
	const runs = "Starting turns on automatic runs for every profile. "
	if notes := strings.Join(ask(), "\n"); strings.Contains(notes, runs) {
		t.Errorf("nothing else to start: %s", notes)
	}
	changeConfig(t, s, func(c *config.Config) {
		c.Inbox = config.InboxConfig{Enabled: true, Email: "a@example.org", Password: "made-up", Server: "127.0.0.1", Port: 1}
		c.AIReplies = config.AIReplies{On: true, APIKey: "made-up", Letters: []string{aireply.Digest("appeal")}}
		c.Options.FormReplyApproved = formreply.Digest()
	})
	want := runs + "They also check your mailbox, give the answers to Claude, send companies the letters you approved, send companies your approved reply about web forms and email you once a day about answers that need you."
	if notes := ask(); !slices.Contains(notes, want) {
		t.Errorf("notes = %q", notes)
	}
	changeConfig(t, s, func(c *config.Config) { c.Schedule.Enabled = true })
	if notes := strings.Join(ask(), "\n"); strings.Contains(notes, runs) {
		t.Errorf("the runs are on already: %s", notes)
	}
}

// A yes covers the account too, which the letters don't show.
func TestApprovalCoversTheSendingAccount(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	elsewhere := smtptest.Start(t)
	letters := func() error { _, err := pageCall(s, "send_letters", sendLettersInput{}, s.planLetters); return err }
	every := func() error {
		_, err := pageCall(s, "set_everyone", setEveryoneInput{On: true}, s.planWithOS(t, noScheduler()))
		return err
	}
	if !waits(letters()) || !waits(every()) {
		t.Fatal("not asked")
	}
	approveAllPending(t, s)
	changeConfig(t, s, func(c *config.Config) { c.Email.SMTP.Port = elsewhere.Port })
	if err := letters(); !waits(err) {
		t.Errorf("send_letters: %v", err)
	}
	if err := every(); !waits(err) {
		t.Errorf("set_everyone: %v", err)
	}
}

// The process was killed with a letter in hand.
func TestInterruptedLetterIsLeftOutAndNamed(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	id := broker.OperatorIDs[0]
	if err := s.store.StartSend(&history.Record{ProfileID: "alice", BrokerID: id, Email: "privacy@" + id + ".example", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	a, _, err := s.planLetters(context.Background(), sendLettersInput{})
	if err != nil || a.Count != 2 || slices.Contains(a.Companies, id+" Inc") {
		t.Errorf("question = %+v, %v", a, err)
	}
	out, err := s.getLetters(context.Background(), emptyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if others := out["others"].([]otherLetter); len(others) != 1 || others[0].BrokerID != id || !strings.Contains(others[0].Why, "may have been sent, the user should check their Sent folder") {
		t.Errorf("others = %+v", others)
	}
}

func TestSetEveryoneLeavesOutAnInterruptedCompany(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	if err := s.store.StartSend(&history.Record{ProfileID: "alice", BrokerID: "acme", Email: "privacy@acme.example", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	a, _, err := s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true})
	if err != nil || a.Count != 1 || !slices.Equal(a.Companies, []string{"Globex"}) {
		t.Errorf("question = %+v, %v", a, err)
	}
	out, err := s.getLetters(context.Background(), emptyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if v := out["everyone"].(everyoneOut); v.Left != 1 || !slices.Equal(v.MayBeGone, []string{"Acme Data"}) {
		t.Errorf("everyone = %+v", v)
	}
	if want := `Left out, because a letter may have been sent, check your Sent folder: "Acme Data".`; !slices.Contains(a.Notes, want) {
		t.Errorf("notes = %q", a.Notes)
	}
	if err := s.store.StartSend(&history.Record{ProfileID: "alice", BrokerID: "globex", Email: "privacy@globex.example", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true})
	if !isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), "may have been sent") || !strings.Contains(err.Error(), "Globex") || !strings.Contains(err.Error(), "Sent folder") {
		t.Errorf("only those left: %v", err)
	}
}

func TestGetLettersWordsTheResultForTheAssistant(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	job, _ := s.jobs.CreateIfNoActive(3, "alice")
	job.SetDailyLimit(1)
	job.Locked(func() { job.Skipped = []actions.SkippedCompany{{Name: "Acme Data", Why: actions.MayHaveGone}} })
	job.Pause(1, "Daily limit of 1 emails reached. 2 brokers remaining. Click Send all again tomorrow to send the rest.")
	cs, _ := boxes(t, s, func() string { return "Send" }) // the client checks the schema
	out, problem := callTool(t, cs, "get_letters", nil)
	if problem != "" {
		t.Fatal(problem)
	}
	sending := out["sending"].(m)
	if text := sending["problem"].(string); strings.Contains(text, "Click") || !strings.Contains(text, "Daily limit of 1 emails reached.") || !strings.Contains(text, "send_letters") {
		t.Errorf("problem = %q", text)
	}
	if skipped := sending["skipped"].([]any); len(skipped) != 1 || skipped[0].(m)["name"] != "Acme Data" {
		t.Errorf("skipped = %v", skipped)
	}
}

func TestEveryoneStopsWithoutABrokerList(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	changeConfig(t, s, func(c *config.Config) { c.Schedule.Enabled, c.Schedule.AllBrokers = true, []string{"alice", "bob"} })
	s.opts.BrokerPath = filepath.Join(t.TempDir(), "gone.yaml")
	if _, _, err := s.env(); err == nil {
		t.Fatal("the list can be read")
	}
	if _, err := s.stopEveryone(); err != nil {
		t.Fatal(err)
	}
	if cfg, err := config.Load(s.opts.ConfigPath); err != nil || cfg.Schedule.SendsFor("alice") || !cfg.Schedule.SendsFor("bob") {
		t.Errorf("schedule after the stop: %v", err)
	}
}

func TestSetEveryoneIsOnlyForThisProfile(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	changeConfig(t, s, func(c *config.Config) { c.Schedule.AllBrokers = []string{"bob"} })
	if _, _, err := s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true}); !isRefusal(err, actions.Blocked) || !strings.Contains(err.Error(), `"bob"`) {
		t.Errorf("err = %v", err)
	}
}

func TestSetEveryoneShowsEachDifferentLetter(t *testing.T) {
	s := lettersService(t, smtptest.Start(t))
	db, err := broker.LoadList(s.opts.BrokerPath, "", "")
	if err != nil {
		t.Fatal(err)
	}
	db.Brokers = append(db.Brokers, broker.Broker{ID: "ai", Name: "Made-up AI", Email: "privacy@ai.example", Region: "us", Category: "ai-provider"})
	if err := db.Save(s.opts.BrokerPath); err != nil {
		t.Fatal(err)
	}
	changeConfig(t, s, func(c *config.Config) { c.Options.AIProviders = true })
	a, _, err := s.planWithOS(t, noScheduler())(context.Background(), setEveryoneInput{On: true})
	if err != nil {
		t.Fatal(err)
	}
	if emails := a.page["emails"].([]emailDraft); a.Count != 3 || len(emails) != 2 || emails[1].BrokerID != "ai" || !slices.Contains(a.Notes, `Letter 2 goes to: "Made-up AI".`) {
		t.Errorf("question = %+v", a)
	}
}
