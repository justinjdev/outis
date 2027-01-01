// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
)

func TestChangeSettingsAllOrNone(t *testing.T) {
	e := testEnv(t)
	before, _ := os.ReadFile(e.ConfigPath)
	for name, in := range map[string][]Setting{
		"bad value":    {{"options.followup", "true"}, {"options.daily_send_limit", "many"}},
		"out of range": {{"options.followup", "true"}, {"options.resend_after_days", "3651"}},
		"unknown":      {{"options.followup", "true"}, {"options.nope", "1"}},
		"twice":        {{"options.followup", "true"}, {"Options.FollowUp", "false"}},
		"company":      {{"options.followup", "true"}, {"options.excluded_brokers", "acme,akme"}},
		"old wording":  {{"ai_replies.letters", strings.Repeat("ab", 32)}},
	} {
		if err := e.ChangeSettings(in); refusal(err) != Invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"email.smtp.host", "email.smtp.password", "ai_replies.api_key", "ai_replies.daily_to", "options.broker_file", "passphrase_protected", "schedule.all_brokers", "profiles"} {
		if err := e.ChangeSettings([]Setting{{"options.followup", "true"}, {name, "x"}}); refusal(err) != Blocked || !strings.Contains(err.Error(), SettingPage(name)+" page") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after, _ := os.ReadFile(e.ConfigPath); string(after) != string(before) {
		t.Fatal("something was saved")
	}

	// "custom" needs its text, whichever comes first
	if err := e.ChangeSettings([]Setting{{"options.template", "custom"}, {"options.custom_template", "Hello {{.BrokerName}}"}, {"options.daily_send_limit", "5"}}); err != nil {
		t.Fatal(err)
	}
	if o := e.Cfg.Options; o.Template != "custom" || o.DailySendLimit != 5 {
		t.Errorf("%+v", o)
	}
}

func TestChangeSettingsChecksAgainBeforeSaving(t *testing.T) {
	outside := func(t *testing.T, e *Env, change func(*config.Config)) {
		t.Helper()
		if err := config.Update(e.ConfigPath, func(c *config.Config) error { change(c); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		in     []Setting
		change func(*config.Config)
		ok     bool
	}{
		{"free, another setting", []Setting{{"options.daily_send_limit", "100"}}, func(c *config.Config) { c.Options.FollowUp = true }, true},
		{"free, the same setting", []Setting{{"options.daily_send_limit", "100"}}, func(c *config.Config) { c.Options.DailySendLimit = 50 }, false},
		{"free until cycles send", []Setting{{"ai_replies.monthly_limit", "5"}}, func(c *config.Config) { c.Schedule.SendRequests = true }, false},
		{"asked, any other setting", []Setting{{"options.daily_send_limit", "900"}}, func(c *config.Config) { c.Options.FollowUp = true }, false},
		{"asked, who cycles write for", []Setting{{"options.daily_send_limit", "900"}}, func(c *config.Config) { c.Schedule.AllBrokers = []string{"default"} }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := testEnv(t)
			outside(t, e, c.change)
			err := e.ChangeSettings(c.in)
			if c.ok != (err == nil) || !c.ok && refusal(err) != Changed {
				t.Fatalf("err = %v", err)
			}
			saved, lerr := config.Load(e.ConfigPath)
			if lerr != nil {
				t.Fatal(lerr)
			}
			if c.ok && (!saved.Options.FollowUp || saved.Options.DailySendLimit != 100) {
				t.Errorf("lost one of the two: %+v", saved.Options)
			}
			if !c.ok && SettingValue(saved, c.in[0].Name) == c.in[0].Value {
				t.Error("saved all the same")
			}
		})
	}
}

func TestExcludedCompaniesAreSavedByID(t *testing.T) {
	e := testEnv(t)
	if err := e.Update(func(c *config.Config) error { c.Options.ExcludedBrokers = []string{"An Old Name"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.ChangeSettings([]Setting{{"options.excluded_brokers", "an old name, beta data, ACME"}}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.Cfg.Options.ExcludedBrokers, ","); got != "An Old Name,beta,acme" {
		t.Errorf("excluded = %s", got)
	}
}

func TestExcludedKindsMustExist(t *testing.T) {
	e := testEnv(t)
	e.BrokerOverride = "" // the built-in list
	e.Update = e.updateFile
	if err := e.Update(func(c *config.Config) error { c.Options.ExcludedCategories = []string{"an-old-kind"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.ChangeSettings([]Setting{{"options.excluded_categories", "an-old-kind, requires-idd"}}); refusal(err) != Invalid || !strings.Contains(err.Error(), `"requires-idd"`) || !strings.Contains(err.Error(), "people-search") {
		t.Errorf("misspelled: %v", err)
	}
	if err := e.ChangeSettings([]Setting{{"options.excluded_categories", "an-old-kind, People-Search"}}); err != nil || strings.Join(e.Cfg.Options.ExcludedCategories, ",") != "an-old-kind,people-search" {
		t.Errorf("%v %v", e.Cfg.Options.ExcludedCategories, err)
	}
}

// A new company list decides which companies can be excluded, whichever of the
// two is given first.
func TestBrokerListIsSetFirst(t *testing.T) {
	e := testEnv(t)
	e.BrokerOverride = ""
	plan, err := e.PlanSettings([]Setting{{"options.excluded_brokers", "spokeo"}, {"options.broker_list", "verified"}})
	if err != nil || len(plan.Changes) != 2 || plan.Changes[0].Name != "options.broker_list" {
		t.Errorf("%+v %v", plan.Changes, err)
	}
}

func TestSettingsArePlainText(t *testing.T) {
	e := testEnv(t)
	for name, value := range map[string]string{
		"options.excluded_brokers": "ac\u200bme", "inbox.archive_folder": "Done\u202e", "inbox.folder": "IN\nBOX", "options.custom_template": "Hello\u2028{{.BrokerName}}",
		"options.daily_send_limit": "5\u00a0\u200b",
	} {
		if err := e.ChangeSettings([]Setting{{name, value}}); refusal(err) != Invalid || !strings.Contains(err.Error(), "can't") {
			t.Errorf("%s = %q: %v", name, value, err)
		}
	}
	if err := e.ChangeSettings([]Setting{{"options.custom_template", "Hello\r\n\r\n{{.BrokerName}}"}}); err != nil {
		t.Errorf("a letter with lines: %v", err)
	}
}

func TestAValueAboveTheMaximumCanStay(t *testing.T) {
	e := testEnv(t)
	if err := e.Update(func(c *config.Config) error { c.Options.DailySendLimit = 20000; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.ChangeSettings([]Setting{{"options.daily_send_limit", "20000"}, {"options.followup", "true"}}); err != nil || !e.Cfg.Options.FollowUp {
		t.Errorf("left as it is: %v", err)
	}
	if err := e.ChangeSettings([]Setting{{"options.daily_send_limit", "19999"}}); refusal(err) != Invalid {
		t.Errorf("changed: %v", err)
	}
}

func TestApprovedLettersGoByName(t *testing.T) {
	e := testEnv(t)
	plan, err := e.PlanSettings([]Setting{{"ai_replies.letters", "appeal"}, {"options.form_reply_approved", "true"}})
	if err != nil || !plan.Asks {
		t.Fatalf("%+v %v", plan, err)
	}
	if !aireply.Approved(plan.After, "appeal") || aireply.Approved(plan.After, "details") || !formreply.Approved(plan.After) {
		t.Errorf("%+v", plan.After)
	}
	if SettingValue(plan.After, "ai_replies.letters") != "appeal" || SettingValue(plan.After, "options.form_reply_approved") != "true" {
		t.Error("shown by fingerprint")
	}
}

func TestSendingByItselfNeedsAnAccount(t *testing.T) {
	e := testEnv(t)
	if err := e.ChangeSettings([]Setting{{"options.send_mode", "manual"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.ChangeSettings([]Setting{{"options.send_mode", "smtp"}}); refusal(err) != Blocked {
		t.Errorf("without an account: %v", err)
	}
}

func TestAutomation(t *testing.T) {
	e := testEnv(t)
	p := e.Cfg.GetProfiles()[0]
	oldJob, oldSupported := NewJob, SchedulerSupported
	t.Cleanup(func() { NewJob, SchedulerSupported = oldJob, oldSupported })
	SchedulerSupported = func() bool { return true }
	NewJob = func(c *config.Config, path string) (schedule.Job, error) {
		return schedule.Job{ConfigPath: path, Hours: c.Schedule.Hours()}, nil
	}
	var did []string
	var fail error
	e.OS = OSSchedule{
		Installed: func() bool { return false },
		Install:   func(schedule.Job) error { did = append(did, "install"); return fail },
		Remove:    func() error { did = append(did, "remove"); return fail },
	}
	for _, step := range []string{"enable", "install", "remove"} {
		if err := e.Automation(p, step, 0); err != nil {
			t.Errorf("%s: %v", step, err)
		}
	}
	if !e.Cfg.Schedule.Enabled || strings.Join(did, ",") != "install,remove" {
		t.Errorf("enabled %v, did %v", e.Cfg.Schedule.Enabled, did)
	}
	if err := e.Automation(p, "disable", 0); err != nil || e.Cfg.Schedule.Enabled {
		t.Errorf("disable: %v", err)
	}
	if err := e.Automation(p, "interval", 12); err != nil || e.Cfg.Schedule.IntervalHours != 12 {
		t.Errorf("interval: %v", err)
	}
	if err := e.Automation(p, "interval", 5); refusal(err) != Invalid {
		t.Errorf("an interval that is no choice: %v", err)
	}
	if err := e.Automation(p, "nope", 0); refusal(err) != Invalid {
		t.Errorf("unknown: %v", err)
	}
	fail = errors.New("no")
	for _, step := range []string{"install", "remove"} {
		if err := e.Automation(p, step, 0); refusal(err) != Blocked {
			t.Errorf("%s that fails: %v", step, err)
		}
	}

	if err := e.Automation(p, "run", 0); refusal(err) != Blocked {
		t.Errorf("run without a way to: %v", err)
	}
	runs := 0
	e.StartRun = func() bool { runs++; return true }
	if err := e.Automation(p, "run", 0); err != nil || runs != 1 {
		t.Errorf("run: %v", err)
	}
	e.Busy = func(string) bool { return true }
	if err := e.Automation(p, "run", 0); refusal(err) != Busy || runs != 1 {
		t.Errorf("run during a send: %v", err)
	}
	if AutomationRule("install") != config.RuleBox || AutomationRule("enable") != config.RuleBox || AutomationRule("run") != config.RuleBox ||
		AutomationRule("remove") != config.RuleFree || AutomationRule("disable") != config.RuleFree {
		t.Error("starting must ask and stopping must not")
	}
}

// The person confirms what sending does before anything sends by itself.
func TestStartingToSendIsGated(t *testing.T) {
	e := testEnv(t)
	p := e.Cfg.GetProfiles()[0]
	if err := e.ChangeSettings([]Setting{{"schedule.send_requests", "true"}}); refusal(err) != Blocked || !strings.Contains(err.Error(), "Before your first send") {
		t.Errorf("send_requests: %v", err)
	}
	if err := e.Update(func(c *config.Config) error { c.Schedule.AllBrokers = []string{p.ID}; return nil }); err != nil {
		t.Fatal(err)
	}
	installed := false
	e.OS.Install = func(schedule.Job) error { installed = true; return nil }
	e.StartRun = func() bool { installed = true; return true }
	for _, step := range []string{"enable", "install", "run"} {
		if err := e.Automation(p, step, 0); refusal(err) != Blocked {
			t.Errorf("%s: %v", step, err)
		}
	}
	if err := e.ChangeSettings([]Setting{{"schedule.enabled", "true"}}); refusal(err) != Blocked {
		t.Errorf("schedule.enabled: %v", err)
	}
	_ = e.Store.Close()
	if err := e.Automation(p, "enable", 0); refusal(err) != Blocked || !strings.Contains(err.Error(), "history") {
		t.Errorf("with an unreadable history: %v", err)
	}
	if installed || e.Cfg.Schedule.Enabled {
		t.Error("it was started")
	}
}

// Whichever setting comes last, an automatic run never sends for someone who
// hasn't confirmed, and every way back stays open.
func TestStartBlockedInAnyOrder(t *testing.T) {
	account := config.EmailConfig{From: "a@example.org", SMTP: config.SMTPConfig{Host: "127.0.0.1", Port: 1}}
	for _, last := range []struct{ name, off, on string }{
		{"options.send_mode", "manual", "smtp"},
		{"options.dry_run", "true", "false"},
		{"schedule.send_requests", "false", "true"},
		{"schedule.enabled", "false", "true"},
	} {
		t.Run(last.name, func(t *testing.T) {
			e := testEnv(t)
			if err := e.Update(func(c *config.Config) error {
				c.Email, c.Schedule = account, config.Schedule{Enabled: true, SendRequests: true}
				k, _ := config.LookupKey(last.name)
				return k.Set(c, last.off)
			}); err != nil {
				t.Fatal(err)
			}
			if err := e.ChangeSettings([]Setting{{last.name, last.on}}); refusal(err) != Blocked || !strings.Contains(err.Error(), "Before your first send") {
				t.Errorf("turned on last: %v", err)
			}
			if err := e.ChangeSettings([]Setting{{"options.followup", "true"}, {"options.daily_send_limit", "5"}}); err != nil {
				t.Errorf("a change that starts nothing: %v", err)
			}
			if err := e.ChangeSettings([]Setting{{last.name, last.on}, {"schedule.send_requests", "false"}}); last.name != "schedule.send_requests" && err != nil {
				t.Errorf("with the letters turned off: %v", err)
			}
			if err := e.Update(func(c *config.Config) error {
				c.Options.NoticesSeen = []string{SendGateID(config.DefaultProfileID)}
				c.Schedule.SendRequests = true
				k, _ := config.LookupKey(last.name)
				return k.Set(c, last.off)
			}); err != nil {
				t.Fatal(err)
			}
			if err := e.ChangeSettings([]Setting{{last.name, last.on}}); err != nil {
				t.Errorf("once confirmed: %v", err)
			}
		})
	}
}

// Only one of two people has confirmed: the refusal says who hasn't.
func TestStartBlockedNamesTheProfile(t *testing.T) {
	e := testEnv(t)
	setup := func(change func(*config.Config)) {
		t.Helper()
		if err := e.Update(func(c *config.Config) error {
			sam := config.NamedProfile{ID: "sam", Profile: pat()}
			c.Profiles = []config.NamedProfile{c.Profiles[0], sam}
			c.Email = config.EmailConfig{From: "a@example.org", SMTP: config.SMTPConfig{Host: "127.0.0.1", Port: 1}}
			c.Options.NoticesSeen = []string{SendGateID(config.DefaultProfileID)}
			c.Options.SendMode, c.Options.DryRun = "", false
			c.Schedule = config.Schedule{Enabled: true, SendRequests: true}
			change(c)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(err error, want ...string) {
		t.Helper()
		for _, w := range append(want, "“sam”") {
			if refusal(err) != Blocked || !strings.Contains(err.Error(), w) {
				t.Errorf("no %q in: %v", w, err)
			}
		}
		if err != nil && strings.Contains(err.Error(), "default") {
			t.Errorf("names someone who confirmed: %v", err)
		}
	}
	setup(func(c *config.Config) { c.Options.DryRun = true })
	refused(e.ChangeSettings([]Setting{{"options.dry_run", "false"}}), "before automatic runs can send")
	refused(e.Automation(e.Cfg.Profiles[0], "run", 0))
	setup(func(c *config.Config) { c.Options.SendMode = "manual" })
	refused(e.ChangeSettings([]Setting{{"options.send_mode", "smtp"}}), "Check my mailbox only")
	setup(func(c *config.Config) {
		c.Options.SendMode, c.Schedule.SendRequests, c.Schedule.AllBrokers = "manual", false, []string{"sam"}
	})
	refused(e.ChangeSettings([]Setting{{"options.send_mode", "smtp"}}), "stop them on the Letters page")
}

func TestWithoutAccount(t *testing.T) {
	account := config.EmailConfig{SMTP: config.SMTPConfig{Host: "127.0.0.1"}}
	c := &config.Config{
		Profiles: []config.NamedProfile{{ID: "pat", Profile: pat(), Mail: &config.MailConfig{Email: &account}}, {ID: "sam", Profile: pat()}},
		Schedule: config.Schedule{AllBrokers: []string{"pat"}},
	}
	if got := WithoutAccount(c); got != nil {
		t.Errorf("nothing is sent for sam: %v", got)
	}
	c.Schedule.SendRequests = true
	if got := WithoutAccount(c); !slices.Equal(got, []string{"sam"}) {
		t.Errorf("got %v", got)
	}
}

func TestWorkOf(t *testing.T) {
	all := config.Config{
		Profiles:  []config.NamedProfile{{ID: "default", Profile: pat()}},
		Options:   config.Options{FormReplyApproved: formreply.Digest()},
		Schedule:  config.Schedule{SendRequests: true},
		Inbox:     config.InboxConfig{Enabled: true, Email: "a@example.org", AutoArchive: true},
		AIReplies: config.AIReplies{On: true, APIKey: "made-up", Letters: []string{aireply.Digest("appeal")}},
	}
	for name, c := range map[string]struct {
		change func(*config.Config)
		want   CycleWork
	}{
		"everything":     {func(*config.Config) {}, CycleWork{true, true, true, true, true, true, true}},
		"by hand":        {func(c *config.Config) { c.Options.SendMode = "manual" }, CycleWork{Mailbox: true, Moves: true, AIReads: true}},
		"test run":       {func(c *config.Config) { c.Options.DryRun = true }, CycleWork{Mailbox: true, Moves: true, AIReads: true}},
		"no mailbox":     {func(c *config.Config) { c.Inbox.Enabled = false }, CycleWork{Requests: true}},
		"no key":         {func(c *config.Config) { c.AIReplies.APIKey = "" }, CycleWork{Requests: true, Mailbox: true, Moves: true, FormReply: true}},
		"no letters":     {func(c *config.Config) { c.AIReplies.Letters = []string{"old"} }, CycleWork{true, true, true, true, false, true, true}},
		"nothing moved":  {func(c *config.Config) { c.Inbox.AutoArchive = false }, CycleWork{true, true, false, true, true, true, true}},
		"no requests":    {func(c *config.Config) { c.Schedule.SendRequests = false }, CycleWork{false, true, true, true, true, true, true}},
		"no daily email": {func(c *config.Config) { c.AIReplies.NoDailyEmail = true }, CycleWork{true, true, true, true, true, true, false}},
	} {
		cfg := all.Clone()
		c.change(cfg)
		if got := WorkOf(cfg); got != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// The warning follows what a run really holds back, so the two are compared.
func TestSecondLettersMatchesHolding(t *testing.T) {
	e := testEnv(t)
	now := time.Now()
	req := &history.Record{ProfileID: "default", BrokerID: "acme", BrokerName: "Acme Data", Status: history.StatusSent, Template: "tdpsa", SentAt: now.AddDate(0, 0, -40), PipelineStatus: history.PipelineAwaitingResponse}
	if err := e.Store.Add(req); err != nil {
		t.Fatal(err)
	}
	latest, err := e.Store.LatestRequests("default")
	if err != nil || len(latest) != 1 {
		t.Fatalf("%v %v", latest, err)
	}
	if err := e.Store.SaveAIReview(&history.AIReview{ResponseID: 1, ProfileID: "default", BrokerID: "acme", BrokerName: "Acme Data", RequestID: latest[0].ID, State: history.AIDone, Action: aireply.ActionWait}); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"TX", "OH"} {
		for _, letters := range [][]string{nil, {"details"}, {"appeal"}, {"overdue"}, {"details", "appeal", "overdue"}} {
			for _, on := range []bool{true, false} {
				c := e.Cfg.Clone()
				c.Profiles[0].Country, c.Profiles[0].State = "US", state
				c.Options.Template, c.Schedule.SendRequests = "gdpr", true
				c.Inbox = config.InboxConfig{Enabled: true, Email: "a@example.org"}
				c.AIReplies = config.AIReplies{On: on, APIKey: "made-up"}
				for _, l := range letters {
					c.AIReplies.Letters = append(c.AIReplies.Letters, aireply.Digest(l))
				}
				held, err := aireply.Holding(c, e.Store, c.Profiles[0], now)
				if err != nil {
					t.Fatal(err)
				}
				off, elsewhere := SecondLetters(c)
				if safe := len(off) == 0 && !elsewhere; safe != (len(held) == 1) {
					t.Errorf("%s, letters %v, AI %v: held %v, but off %v, elsewhere %v", state, letters, on, held, off, elsewhere)
				}
				c.Inbox.Enabled = false
				if off, _ := SecondLetters(c); !slices.Contains(off, "the mailbox check") {
					t.Errorf("%s: no mailbox, off %v", state, off)
				}
			}
		}
	}
}

func TestSettingsBeforeSetup(t *testing.T) {
	e := &Env{}
	for _, step := range []string{"enable", "disable", "interval", "install", "run"} {
		if err := e.Automation(config.NamedProfile{}, step, 6); refusal(err) != Blocked {
			t.Errorf("%s: %v", step, err)
		}
	}
	if err := e.ChangeSettings([]Setting{{"options.dry_run", "true"}}); refusal(err) != Blocked {
		t.Errorf("settings: %v", err)
	}
}

func TestCheckSetting(t *testing.T) {
	if CheckSetting("options.rate_limit_ms", "3600000") != nil || CheckSetting("options.rate_limit_ms", "3600001") == nil || CheckSetting("nope", "1") == nil {
		t.Error("limits")
	}
}
