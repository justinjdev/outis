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

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/testenv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// settingsSamples are the sample arguments TestInputSchemasAcceptSamples checks.
var settingsSamples = toolSamples{
	good: map[string][]m{
		"get_profile":  {{}},
		"save_profile": {{"first_name": "Pat"}, {"phone": "", "name_variants": []any{}}, {"additional_emails": []any{"p@example.org"}, "date_of_birth": "1990-01-02"}},
		"get_settings": {{}},
		"change_settings": {
			{"settings": []any{map[string]any{"name": "options.dry_run", "value": "true"}}},
			{"automation": "off"},
		},
	},
	bad: map[string][]m{
		"save_profile": {{"national_id": "1"}, {"advertising_ids": []any{"x"}}, {"password": "x"}, {"mail": map[string]any{}}, {"first_name": ""}, {"phone": nil}, {"name_variants": "x"}},
		"change_settings": {
			{}, {"settings": []any{}}, {"automation": "always"},
			{"settings": []any{map[string]any{"name": "options.dry_run", "value": "true"}}, "automation": "off"},
			{"settings": []any{map[string]any{"name": "email.smtp.password", "value": "x"}}},
		},
	},
	shown: map[string]func(*testing.T){
		"save_profile": func(t *testing.T) {
			s := testService(t)
			v := func(s string) *string { return &s }
			base := profileInput{City: v("Oslo")}
			with := func(change func(*profileInput)) profileInput { in := base; change(&in); return in }
			checkArgumentsShown(t, s.planProfile, base, map[string]profileInput{
				"first_name":         with(func(in *profileInput) { in.FirstName = v("Ali") }),
				"middle_name":        with(func(in *profileInput) { in.MiddleName = v("B") }),
				"last_name":          with(func(in *profileInput) { in.LastName = v("Sample") }),
				"email":              with(func(in *profileInput) { in.Email = v("a@example.org") }),
				"address":            with(func(in *profileInput) { in.Address = v("Road 1") }),
				"city":               with(func(in *profileInput) { in.City = v("Bergen") }),
				"state":              with(func(in *profileInput) { in.State = v("TX") }),
				"zip_code":           with(func(in *profileInput) { in.ZipCode = v("0150") }),
				"country":            with(func(in *profileInput) { in.Country = v("NO") }),
				"phone":              with(func(in *profileInput) { in.Phone = v("+47 22 00 00 00") }),
				"date_of_birth":      with(func(in *profileInput) { in.DateOfBirth = v("1990-01-02") }),
				"nationality":        with(func(in *profileInput) { in.Nationality = v("Norwegian") }),
				"name_variants":      with(func(in *profileInput) { in.NameVariants = []string{"Al"} }),
				"additional_emails":  with(func(in *profileInput) { in.AdditionalEmails = []string{"b@example.org"} }),
				"additional_phones":  with(func(in *profileInput) { in.AdditionalPhones = []string{"22000000"} }),
				"previous_addresses": with(func(in *profileInput) { in.PreviousAddresses = []string{"Road 2, Oslo"} }),
			}, nil)
		},
		"change_settings": func(t *testing.T) {
			s := testService(t)
			set := func(v ...settingInput) changeSettingsInput { return changeSettingsInput{Settings: v} }
			base := set(settingInput{"options.daily_send_limit", "900"})
			for _, other := range []changeSettingsInput{set(settingInput{"options.daily_send_limit", "901"}), set(settingInput{"options.resend_after_days", "90"})} {
				checkArgumentsShown(t, s.planSettings, base, map[string]changeSettingsInput{"settings": other}, map[string]string{"automation": "exclusive with settings, checked below"})
			}
			a, _, err := s.planSettings(context.Background(), changeSettingsInput{Automation: runInApp})
			if err != nil || a.check() != nil || len(a.Changes) != 1 || !strings.Contains(a.Changes[0].After, "while Outis is open, every 6 hours") {
				t.Errorf("automation: %+v, %v", a, err)
			}
		},
	},
}

// settingsClient is a client whose person answers every box with word.
type settingsClient struct {
	*Service
	cs       *mcp.ClientSession
	word     string
	messages []string // boxes
	paged    []string // questions answered on the page
}

func newSettingsClient(t *testing.T, s *Service) *settingsClient {
	c := &settingsClient{Service: s, word: "Save"}
	c.cs = connect(t, s, newProtocol, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		c.messages = append(c.messages, r.Params.Message)
		return choose(c.word)()
	}})
	return c
}

func (c *settingsClient) call(t *testing.T, tool string, args m) (out map[string]any, problem string) {
	t.Helper()
	r, err := c.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		raw, _ := json.Marshal(r.Content)
		return nil, string(raw)
	}
	out, _ = r.StructuredContent.(map[string]any)
	return out, ""
}

// ok calls a tool, approving on the page what doesn't fit in the box.
func (c *settingsClient) ok(t *testing.T, tool string, args m) map[string]any {
	t.Helper()
	out, problem := c.call(t, tool, args)
	if out["waiting"] == true && out["where"] == "page" {
		for _, row := range pendingRows(t, c.Service) {
			var q struct{ Ask ask }
			if err := json.Unmarshal([]byte(row.Preview), &q); err != nil {
				t.Fatal(err)
			}
			message, _ := boxMessage(row.ProfileID, q.Ask)
			c.paged = append(c.paged, message)
		}
		approveAllPending(t, c.Service)
		out, problem = c.call(t, tool, args)
	}
	if problem != "" || out["waiting"] == true {
		t.Fatalf("%s %v: %v %s", tool, args, out, problem)
	}
	return out
}

func (c *settingsClient) config(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load(c.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func (c *settingsClient) outside(t *testing.T, change func(*config.Config)) {
	t.Helper()
	if err := config.Update(c.opts.ConfigPath, func(cfg *config.Config) error { change(cfg); return nil }); err != nil {
		t.Fatal(err)
	}
}

func set(pairs ...string) m {
	var all []any
	for pair := range slices.Chunk(pairs, 2) {
		all = append(all, map[string]any{"name": pair[0], "value": pair[1]})
	}
	return m{"settings": all}
}

func TestProfileToolsWorkBeforeSetup(t *testing.T) {
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	s, err := New(Options{ConfigPath: filepath.Join(dir, "config.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c := newSettingsClient(t, s)

	out := c.ok(t, "get_profile", nil)
	if out["set_up"] != false || len(out["missing"].([]any)) != 3 || !strings.Contains(out["note"].(string), "save_profile") {
		t.Errorf("before setup: %v", out)
	}
	for _, tool := range []string{"get_settings", "change_settings"} {
		if _, problem := c.call(t, tool, map[string]m{"change_settings": set("options.dry_run", "true")}[tool]); !strings.Contains(problem, "save_profile") {
			t.Errorf("%s before setup: %s", tool, problem)
		}
	}
	if _, problem := c.call(t, "save_profile", m{"first_name": "Pat"}); !strings.Contains(problem, "last_name") || !strings.Contains(problem, "email") {
		t.Errorf("half a profile: %s", problem)
	}
	args := m{"first_name": "Pat", "last_name": "Example", "email": "pat@example.org", "country": "Norway"}
	if out, _ := c.call(t, "save_profile", args); out["waiting"] != true {
		t.Fatalf("saved without asking: %v", out)
	}
	if _, err := os.Stat(s.opts.ConfigPath); err == nil {
		t.Fatal("a config was written before the yes")
	}
	if row := pendingRows(t, s)[0].Preview; !strings.Contains(row, "European or worldwide") || !strings.Contains(row, "Norway (NO)") {
		t.Errorf("the question leaves out what setup picks: %s", row)
	}
	if out := c.ok(t, "save_profile", args); out["saved"] != true || out["note"] == nil {
		t.Errorf("saved: %v", out)
	}
	if cfg := c.config(t); cfg.PrimaryProfile().Country != "NO" || !slices.Equal(cfg.Options.Regions, []string{"eu"}) {
		t.Errorf("config: %+v", cfg)
	}
	if out := c.ok(t, "get_profile", nil); out["set_up"] != true || out["first_name"] != "Pat" {
		t.Errorf("after: %v", out)
	}
}

func TestSaveProfileKeepsWhatIsLeftOutAndClearsWhatIsEmpty(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	own := &config.MailConfig{Email: &config.EmailConfig{From: "own@example.org", SMTP: config.SMTPConfig{Host: "mail.example", Port: 587, Password: "made-up"}}}
	c.outside(t, func(cfg *config.Config) {
		p := &cfg.Profiles[0]
		p.Phone, p.City, p.NameVariants, p.PreviousAddresses, p.Mail = "22000000", "Oslo", []string{"Al"}, []string{"Road 2, Oslo"}, own
		p.DateOfBirth, p.NationalID, p.AdvertisingIDs = "1990-01-02", "MADE-UP-ID", []config.AdvertisingID{{Label: "phone", ID: "6d9f1f2e-7c34-4b4e-9a53-0c1f2d3e4a5b"}}
	})
	out := c.ok(t, "get_profile", nil)
	raw, _ := json.Marshal(out)
	for _, secret := range []string{"1990-01-02", "MADE-UP-ID", "6d9f1f2e", "made-up", "mail.example", "own@example.org"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("get_profile returns %s", secret)
		}
	}
	if got, _ := json.Marshal(out["saved_not_shown"]); string(got) != `["date_of_birth","national_id","advertising_ids"]` {
		t.Errorf("saved_not_shown = %s", got)
	}

	c.ok(t, "save_profile", m{"phone": "", "name_variants": []any{}})
	if len(c.messages) != 1 || !strings.Contains(c.messages[0], `Phone: from "22000000" to "".`) || !strings.Contains(c.messages[0], `Other names: from "Al" to "".`) || strings.Contains(c.messages[0], "City") {
		t.Errorf("boxes: %q", c.messages)
	}
	p := c.config(t).Profiles[0]
	if p.Phone != "" || p.NameVariants != nil || p.City != "Oslo" || len(p.PreviousAddresses) != 1 || p.DateOfBirth == "" || p.NationalID == "" || len(p.AdvertisingIDs) != 1 ||
		p.Mail == nil || p.Mail.Email.From != own.Email.From || p.Mail.Email.SMTP.Password != "made-up" {
		t.Errorf("profile = %+v", p)
	}
	c.ok(t, "save_profile", m{"date_of_birth": "1991-01-02"})
	if last := c.messages[len(c.messages)-1]; strings.Contains(last, "1990") || !strings.Contains(last, `to "1991-01-02"`) {
		t.Errorf("the box: %s", last)
	}
	if _, problem := c.call(t, "save_profile", m{"city": "Oslo"}); !strings.Contains(problem, "already") {
		t.Errorf("no change: %s", problem)
	}
}

// A yes to a date of birth must not tell the assistant whether it guessed right.
func TestGuessingTheDateOfBirth(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	c.outside(t, func(cfg *config.Config) { cfg.Profiles[0].DateOfBirth = "1990-01-02" })
	var answers []string
	for _, guess := range []string{"1991-01-02", "1990-01-02"} {
		c.word = "Don't save"
		no, _ := c.call(t, "save_profile", m{"date_of_birth": guess})
		raw, _ := json.Marshal(no)
		answers = append(answers, string(raw)+strings.ReplaceAll(c.messages[len(c.messages)-1], guess, "GUESS"))
	}
	if answers[0] != answers[1] || len(c.messages) != 2 || strings.Contains(c.messages[0], "1990") {
		t.Errorf("a right guess looks different:\n%s\n%s", answers[0], answers[1])
	}
	c.word = "Save"
	if out := c.ok(t, "save_profile", m{"date_of_birth": "1990-01-02", "city": "Oslo"}); out["saved"] != true || !strings.Contains(c.messages[2], "Date of birth") {
		t.Errorf("%v, %q", out, c.messages[2])
	}
}

// What setup picks for the first profile is part of the question.
func TestFirstProfileQuestionCoversTheDefaults(t *testing.T) {
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	s, err := New(Options{ConfigPath: filepath.Join(dir, "config.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	v := func(s string) *string { return &s }
	in := profileInput{FirstName: v("Pat"), LastName: v("Example"), Email: v("pat@example.org")}
	states := map[string]string{}
	for name, o := range map[string]config.Options{"plain": {Template: "gdpr"}, "template": {Template: "ccpa"}, "regions": {Template: "gdpr", Regions: []string{"us"}}} {
		if err := config.Save(s.opts.ConfigPath, &config.Config{Options: o}); err != nil {
			t.Fatal(err)
		}
		a, _, err := s.planProfile(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if other, taken := states[a.State]; taken {
			t.Errorf("%s and %s give the same question", name, other)
		}
		states[a.State] = name
	}
}

func TestSaveProfileAsksAgainWhenTheProfileChanged(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	c.word = "Don't save"
	if out, _ := c.call(t, "save_profile", m{"city": "Oslo"}); out["declined"] != true || c.config(t).Profiles[0].City != "" {
		t.Fatalf("a no: %v", out)
	}
	args := m{"city": "Bergen", "previous_addresses": []any{"Road 1, Oslo", "Road 2, Oslo"}} // two lines: on the page
	c.call(t, "save_profile", args)
	approveAllPending(t, c.Service)
	c.outside(t, func(cfg *config.Config) { cfg.Profiles[0].NationalID = "MADE-UP" }) // not even shown
	if out, _ := c.call(t, "save_profile", args); out["waiting"] != true || c.config(t).Profiles[0].City != "" {
		t.Errorf("the old yes still counted: %v", out)
	}
}

func TestChangeSettingsAsksOnceForAll(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	c.outside(t, func(cfg *config.Config) { cfg.Options.DailySendLimit = 100 })
	out := c.ok(t, "change_settings", set("options.daily_send_limit", "50", "options.excluded_brokers", "Two"))
	if out["saved"] != true || len(c.messages) != 0 {
		t.Fatalf("changes that send less: %v, %d boxes", out, len(c.messages))
	}
	if o := c.config(t).Options; o.DailySendLimit != 50 || !slices.Equal(o.ExcludedBrokers, []string{"two"}) {
		t.Errorf("%+v", o)
	}

	mixed := set("options.daily_send_limit", "60", "options.minimal_details", "true")
	c.word = "Don't save"
	if out, _ := c.call(t, "change_settings", mixed); out["declined"] != true {
		t.Errorf("a no: %v", out)
	}
	if o := c.config(t).Options; o.DailySendLimit != 50 || o.MinimalDetails {
		t.Errorf("saved part of it after a no: %+v", o)
	}
	c.word = "Save"
	c.outside(t, func(cfg *config.Config) { cfg.Options.FollowUp = true }) // from the web page
	c.ok(t, "change_settings", mixed)
	if len(c.messages) != 2 || !strings.Contains(c.messages[1], `Most emails a day: from "50" to "60".`) || !strings.Contains(c.messages[1], `Only name, email and country in letters: from "false" to "true".`) {
		t.Errorf("boxes: %q", c.messages)
	}
	if o := c.config(t).Options; o.DailySendLimit != 60 || !o.MinimalDetails || !o.FollowUp {
		t.Errorf("%+v", o)
	}
	if out := c.ok(t, "change_settings", mixed); out["saved"] != false || len(c.messages) != 2 {
		t.Errorf("no change: %v", out)
	}
}

func TestChangeSettingsWhileTheBoxIsOpen(t *testing.T) {
	s := testService(t)
	cs := connect(t, s, newProtocol, &mcp.ClientOptions{MultiRoundTrip: byHand().MultiRoundTrip, ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) { return nil, nil }})
	c := &settingsClient{Service: s, cs: cs}
	args := set("options.daily_send_limit", "60")
	for name, change := range map[string]func(*config.Config){
		"the same setting": func(cfg *config.Config) { cfg.Options.DailySendLimit = 2 },
		"another one":      func(cfg *config.Config) { cfg.Options.DryRun = true },
		"now free":         func(cfg *config.Config) { cfg.Options.DailySendLimit = 70 },
	} {
		r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "change_settings", Arguments: args})
		if err != nil || len(r.InputRequests) != 1 {
			t.Fatalf("no box: %+v %v", r, err)
		}
		c.outside(t, change)
		before := c.config(t).Options.DailySendLimit
		p := answerWith(r.RequestState, &mcp.ElicitResult{Action: "accept", Content: map[string]any{boxField: "Save"}})
		p.Name, p.Arguments = "change_settings", args
		r, err = cs.CallTool(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		if out, _ := r.StructuredContent.(map[string]any); out["waiting"] != true || c.config(t).Options.DailySendLimit != before {
			t.Errorf("%s: the yes still counted: %v", name, out)
		}
		c.outside(t, func(cfg *config.Config) { cfg.Options.DailySendLimit, cfg.Options.DryRun = 1, false })
	}
}

func TestChangeSettingsRefusals(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	before, _ := os.ReadFile(c.opts.ConfigPath)
	for name, want := range map[string]string{
		"email.smtp.host": "Settings page", "inbox.server": "Settings page", "ai_replies.daily_to": "Settings page", "schedule.all_brokers": "Letters page",
		"options.nope": "no setting", "options.daily_send_limit": "whole number", "options.excluded_categories": "people-search",
	} {
		if _, problem := c.call(t, "change_settings", set("options.minimal_details", "true", name, "x")); !strings.Contains(problem, want) {
			t.Errorf("%s: %s", name, problem)
		}
	}
	if _, problem := c.call(t, "change_settings", set("options.excluded_brokers", "won")); !strings.Contains(problem, "no company") {
		t.Errorf("a misspelled company: %s", problem)
	}
	for _, hidden := range []string{"two\u200b", "t\u202ewo", "one\ntwo"} { // these would be free
		if _, problem := c.call(t, "change_settings", set("options.excluded_brokers", hidden)); !strings.Contains(problem, "can't") {
			t.Errorf("%q: %s", hidden, problem)
		}
	}
	if after, _ := os.ReadFile(c.opts.ConfigPath); string(after) != string(before) || len(c.messages) != 0 {
		t.Error("something was saved or asked")
	}
}

// Turning these off can mean more letters while cycles send.
func TestTurningOffAsksWhileCyclesSend(t *testing.T) {
	for name, value := range map[string]string{"ai_replies.on": "false", "inbox.enabled": "false", "ai_replies.letters": "", "ai_replies.monthly_limit": "5"} {
		t.Run(name, func(t *testing.T) {
			c := newSettingsClient(t, testService(t))
			for _, sends := range []bool{false, true} {
				c.outside(t, func(cfg *config.Config) {
					cfg.AIReplies = config.AIReplies{On: true, APIKey: "made-up", Letters: []string{aireply.Digest("appeal")}}
					cfg.Inbox = config.InboxConfig{Enabled: true, Provider: "fastmail", Email: "a@example.org", Password: "made-up"}
					cfg.Schedule.SendRequests = sends
				})
				c.ok(t, "change_settings", set(name, value))
				if asked := len(c.questions(t)) == 1; asked != sends {
					t.Errorf("cycles send: %v, asked: %v", sends, asked)
				}
			}
			if asked := c.questions(t); len(asked) == 1 && !strings.Contains(asked[0], "write again to a company that already answered") {
				t.Errorf("it doesn't say why: %s", asked[0])
			}
		})
	}
}

func TestApprovingALetterShowsItsWholeText(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	p := c.config(t).Profiles[0]
	args := set("ai_replies.letters", "appeal", "options.form_reply_approved", "true")
	c.call(t, "change_settings", args)
	var row struct{ Ask ask }
	if err := json.Unmarshal([]byte(pendingRows(t, c.Service)[0].Preview), &row); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(row.Ask.Text, aireply.Preview("appeal", p)) || !strings.Contains(row.Ask.Text, "on a web form") || strings.Contains(row.Ask.Text, aireply.Preview("details", p)) {
		t.Errorf("text = %s", row.Ask.Text)
	}
	c.ok(t, "change_settings", args)
	if cfg := c.config(t); !aireply.Approved(cfg, "appeal") || aireply.Approved(cfg, "details") || cfg.Options.FormReplyApproved == "" {
		t.Errorf("%+v", cfg)
	}
}

func TestStartingToSendSaysHowManyCompanies(t *testing.T) {
	s := testService(t)
	c := newSettingsClient(t, s)
	c.outside(t, func(cfg *config.Config) {
		cfg.Options.SendMode, cfg.Options.DailySendLimit = "", 30
		cfg.Email = config.EmailConfig{From: "a@example.org", SMTP: config.SMTPConfig{Host: "127.0.0.1", Port: 1}}
	})
	if _, problem := c.call(t, "change_settings", set("schedule.send_requests", "true")); !strings.Contains(problem, "Before your first send") {
		t.Errorf("before the first send is confirmed: %s", problem)
	}
	c.outside(t, func(cfg *config.Config) {
		cfg.Options.NoticesSeen = []string{actions.SendGateID("alice"), actions.SendGateID("bob")}
	})
	c.ok(t, "change_settings", set("schedule.send_requests", "true", "options.excluded_brokers", "two"))
	// one company is left, for two people
	if asked := c.questions(t); len(asked) != 1 || !strings.Contains(asked[0], "write to 1 company, up to 30 requests a day") {
		t.Errorf("asked: %q", asked)
	}
}

func TestAutomationTool(t *testing.T) {
	s := testService(t)
	c := newSettingsClient(t, s)
	c.ok(t, "change_settings", m{"automation": "app"})
	if len(c.messages) != 1 || !c.config(t).Schedule.Enabled {
		t.Errorf("on: %q", c.messages)
	}
	if out := c.ok(t, "change_settings", m{"automation": "app"}); out["saved"] != false {
		t.Errorf("on twice: %v", out)
	}
	c.ok(t, "change_settings", m{"automation": "off"})
	if len(c.messages) != 1 || c.config(t).Schedule.Enabled {
		t.Errorf("off: %q", c.messages)
	}

	s.demo = &demoState{}
	if _, problem := c.call(t, "change_settings", m{"automation": "computer"}); !strings.Contains(problem, "demo") {
		t.Errorf("in the demo: %s", problem)
	}
}

// fakeScheduler stands in for the computer's own scheduler.
type fakeScheduler struct {
	installed bool
	did       []string
	fail      error
}

func useFakeScheduler(t *testing.T) *fakeScheduler {
	t.Helper()
	f := &fakeScheduler{}
	oldOS, oldJob, oldSupported := computerSchedule, actions.NewJob, actions.SchedulerSupported
	t.Cleanup(func() { computerSchedule, actions.NewJob, actions.SchedulerSupported = oldOS, oldJob, oldSupported })
	actions.SchedulerSupported = func() bool { return true }
	actions.NewJob = func(c *config.Config, path string) (schedule.Job, error) {
		return schedule.Job{ConfigPath: path, Hours: c.Schedule.Hours()}, nil
	}
	do := func(what string, installed bool) error {
		f.did = append(f.did, what)
		if f.fail == nil {
			f.installed = installed
		}
		return f.fail
	}
	computerSchedule = func(*actions.Env) actions.OSSchedule {
		return actions.OSSchedule{
			Installed: func() bool { return f.installed },
			Install:   func(schedule.Job) error { return do("install", true) },
			Remove:    func() error { return do("remove", false) },
		}
	}
	return f
}

func TestAutomationByTheComputer(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	f := useFakeScheduler(t)
	c.word = "Don't save"
	if out, _ := c.call(t, "change_settings", m{"automation": "computer"}); out["declined"] != true && out["where"] != "page" || len(f.did) != 0 {
		t.Fatalf("without a yes: %v, %q", out, f.did)
	}
	c = newSettingsClient(t, testService(t))
	if out := c.ok(t, "change_settings", m{"automation": "computer"}); out["saved"] != true || !f.installed || c.config(t).Schedule.Enabled {
		t.Errorf("computer: %v, did %q", out, f.did)
	}
	if asked := c.questions(t); len(asked) != 1 || !strings.Contains(asked[0], "even when Outis is closed") {
		t.Errorf("asked %q", asked)
	}
	if _, problem := c.call(t, "change_settings", m{"automation": "app"}); !strings.Contains(problem, "Turn automation off first") || c.config(t).Schedule.Enabled {
		t.Errorf("app while the computer runs it: %s", problem)
	}

	c.outside(t, func(cfg *config.Config) { cfg.Schedule.Enabled = true })
	f.fail = errors.New("no permission")
	out := c.ok(t, "change_settings", m{"automation": "off"})
	note, _ := out["note"].(string)
	raw, _ := json.Marshal(out["changed"])
	if c.config(t).Schedule.Enabled || !f.installed || string(raw) != `[{"after":"false","before":"true","name":"schedule.enabled"}]` ||
		!strings.Contains(note, "no permission") || !strings.Contains(note, "now on by this computer's scheduler") {
		t.Errorf("half off: %v", out)
	}
	if _, problem := c.call(t, "change_settings", m{"automation": "off"}); !strings.Contains(problem, "no permission") {
		t.Errorf("nothing done: %s", problem)
	}
	f.fail = nil
	if out := c.ok(t, "change_settings", m{"automation": "off"}); out["saved"] != true || out["note"] != nil || f.installed {
		t.Errorf("off: %v, did %q", out, f.did)
	}
}

// A config that can't be saved must not cost the person the job they have.
func TestAutomationOffSavesFirst(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	f := useFakeScheduler(t)
	f.installed = true
	c.outside(t, func(cfg *config.Config) { cfg.Schedule.Enabled = true })
	if err := os.Chmod(c.opts.ConfigPath, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, problem := c.call(t, "change_settings", m{"automation": "off"}); problem == "" || !f.installed || len(f.did) != 0 {
		t.Errorf("%s, did %q", problem, f.did)
	}
}

// questions is everything the person was asked so far, in boxes and on the page.
func (c *settingsClient) questions(t *testing.T) []string {
	t.Helper()
	asked := slices.Clone(c.messages)
	return append(asked, c.paged...)
}

// Each thing an automatic run does is named, wherever it is started.
func TestQuestionsSayWhatRunsDo(t *testing.T) {
	const reach, mailbox, claude = "Automatic runs write to 2 companies", "check your mailbox", "give the answers to Claude"
	const letters, form, daily = "the letters you approved", "your approved reply about web forms", "email you once a day"
	const none, nothing = "send no new requests", "nothing to do now: no mailbox"
	const again = "may then write again to a company that already answered"
	const elsewhere = "outside Texas law it only waits where you replied yourself"
	const moves, account = "move handled answers to another folder", "No mail account is connected yet, so none of these emails go out"
	all := []string{moves, account, reach, mailbox, claude, letters, form, daily, none, nothing, again, elsewhere, "Off then"}
	texas := func(cfg *config.Config) {
		for i := range cfg.Profiles {
			cfg.Profiles[i].Country, cfg.Profiles[i].State = "US", "TX"
		}
	}
	approve := func(ids ...string) func(*config.Config) {
		return func(cfg *config.Config) {
			cfg.AIReplies.Letters = nil
			for _, id := range ids {
				cfg.AIReplies.Letters = append(cfg.AIReplies.Letters, aireply.Digest(id))
			}
		}
	}
	full := func(cfg *config.Config) {
		cfg.Options.SendMode, cfg.Options.FormReplyApproved = "", formreply.Digest()
		cfg.Options.NoticesSeen = []string{actions.SendGateID("alice"), actions.SendGateID("bob")}
		cfg.Email = config.EmailConfig{From: "a@example.org", SMTP: config.SMTPConfig{Host: "127.0.0.1", Port: 1}}
		cfg.Inbox = config.InboxConfig{Enabled: true, Provider: "fastmail", Email: "a@example.org", Password: "made-up"}
		cfg.AIReplies = config.AIReplies{On: true, APIKey: "made-up", Letters: []string{aireply.Digest("appeal")}}
	}
	sends := func(cfg *config.Config) { cfg.Schedule.SendRequests = true }
	for _, x := range []struct {
		name   string
		change []func(*config.Config)
		args   m
		want   []string
	}{
		{"app, mailbox only", []func(*config.Config){full}, m{"automation": "app"}, []string{mailbox, claude, letters, form, daily, none}},
		{"the setting behind it", []func(*config.Config){full}, set("schedule.enabled", "true"), []string{mailbox, claude, letters, form, daily, none}},
		{"computer, everything", []func(*config.Config){full, sends, texas, approve("overdue")}, m{"automation": "computer"}, []string{reach, mailbox, claude, letters, form, daily}},
		{"everything, outside Texas", []func(*config.Config){full, sends, approve("overdue")}, m{"automation": "computer"}, []string{reach, mailbox, claude, letters, form, daily, again, elsewhere}},
		{"moving answers", []func(*config.Config){full}, set("inbox.auto_archive", "true"), []string{mailbox, moves, claude, letters, form, daily, none}},
		{"no mail account", []func(*config.Config){full, func(cfg *config.Config) { cfg.Email = config.EmailConfig{} }}, m{"automation": "app"}, []string{mailbox, claude, letters, form, daily, none, account}},
		{"only the appeal letter", []func(*config.Config){full, texas}, set("schedule.send_requests", "true"), []string{reach, mailbox, claude, letters, form, daily, again, "Off then: the letter about a missed deadline."}},
		{"no mailbox", nil, m{"automation": "app"}, []string{nothing}},
		{"no mailbox, by setting", nil, set("schedule.enabled", "true"), []string{nothing}},
		{"by hand", []func(*config.Config){full, func(cfg *config.Config) { cfg.Options.SendMode = "manual" }}, m{"automation": "app"}, []string{mailbox, claude, none}},
		{"requests, nothing else on", []func(*config.Config){full, texas, func(cfg *config.Config) {
			cfg.Options.FormReplyApproved, cfg.Inbox.Enabled, cfg.AIReplies.On, cfg.AIReplies.Letters = "", false, false, nil
		}}, set("schedule.send_requests", "true"), []string{reach, again, "Off then: the mailbox check, AI replies, the letter about a missed deadline."}},
		{"sending again after AI replies went off", []func(*config.Config){full, sends, texas, approve("overdue"), func(cfg *config.Config) { cfg.Options.SendMode, cfg.AIReplies.On = "manual", false }},
			set("options.send_mode", "smtp"), []string{reach, mailbox, form, again, "Off then: AI replies."}},
		{"no longer a test run", []func(*config.Config){full, sends, texas, approve("overdue"), func(cfg *config.Config) { cfg.Options.DryRun, cfg.Inbox.Enabled = true, false }},
			set("options.dry_run", "false"), []string{reach, again, "Off then: the mailbox check."}},
		{"another letter", []func(*config.Config){full}, set("ai_replies.letters", "appeal,details"), []string{mailbox, claude, letters, form, daily, none}},
		{"a wider limit", []func(*config.Config){full, sends}, set("options.daily_send_limit", "40"), []string{reach}},
		{"nothing to do with runs", []func(*config.Config){full}, set("options.followup", "true"), nil},
	} {
		t.Run(x.name, func(t *testing.T) {
			c := newSettingsClient(t, testService(t))
			useFakeScheduler(t)
			c.outside(t, func(cfg *config.Config) {
				for _, change := range x.change {
					change(cfg)
				}
			})
			c.ok(t, "change_settings", x.args)
			asked := c.questions(t)
			if len(asked) != 1 {
				t.Fatalf("asked %q", asked)
			}
			for _, note := range all {
				wanted := slices.ContainsFunc(x.want, func(w string) bool { return strings.Contains(w, note) })
				if got := strings.Contains(asked[0], note); got != wanted {
					t.Errorf("%q: said %v, wanted %v in %s", note, got, wanted, asked[0])
				}
			}
			for _, w := range x.want {
				if !strings.Contains(asked[0], w) {
					t.Errorf("no %q in %s", w, asked[0])
				}
			}
		})
	}
}

func TestChangesByAnAssistantAreLogged(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	useFakeScheduler(t)
	c.outside(t, func(cfg *config.Config) { cfg.Options.DailySendLimit = 100 })
	c.ok(t, "change_settings", set("options.daily_send_limit", "50", "options.excluded_brokers", "two"))
	c.ok(t, "change_settings", set("options.daily_send_limit", "50")) // no change
	c.ok(t, "save_profile", m{"phone": "22000000", "date_of_birth": "1990-01-02"})
	c.ok(t, "change_settings", m{"automation": "computer"})
	dir := filepath.Dir(c.opts.ConfigPath)
	got, err := actions.AssistantChanges(dir)
	if err != nil || len(got) != 3 || !strings.HasPrefix(got[0].By, "mcp:") {
		t.Fatalf("%+v %v", got, err)
	}
	if !slices.Equal(got[0].Changes, []actions.LoggedValue{{Name: "automation", Before: "off", After: "computer"}}) ||
		!slices.Equal(got[1].Changes, []actions.LoggedValue{{Name: "profile: Phone"}, {Name: "profile: Date of birth"}}) ||
		!slices.Equal(got[2].Changes, []actions.LoggedValue{{Name: "options.daily_send_limit", Before: "100", After: "50"}, {Name: "options.excluded_brokers", Before: "none", After: "two"}}) {
		t.Errorf("%+v", got)
	}

	path := filepath.Join(dir, "assistant-changes.log")
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	for tool, args := range map[string]m{"change_settings": set("options.daily_send_limit", "40"), "save_profile": {"city": "Oslo"}} {
		if out := c.ok(t, tool, args); out["saved"] != true || !strings.Contains(out["note"].(string), "could not add it") {
			t.Errorf("%s: a log that can't be written: %v", tool, out)
		}
	}
	if cfg := c.config(t); cfg.Options.DailySendLimit != 40 || cfg.Profiles[0].City != "Oslo" {
		t.Error("a change was lost with its line in the log")
	}
}

func TestGetSettingsHoldsNoSecret(t *testing.T) {
	c := newSettingsClient(t, testService(t))
	c.outside(t, func(cfg *config.Config) {
		cfg.Email = config.EmailConfig{From: "from@example.org", SMTP: config.SMTPConfig{Host: "smtp.example", Port: 587, Username: "user-x", Password: "SECRET-1"}}
		cfg.Inbox = config.InboxConfig{Enabled: true, Server: "imap.example", Port: 993, Email: "box@example.org", Password: "SECRET-2"}
		cfg.AIReplies.APIKey, cfg.AIReplies.DailyTo = "SECRET-3", "daily@example.org"
	})
	out := c.ok(t, "get_settings", nil)
	raw, _ := json.Marshal(out)
	for _, v := range []string{"SECRET", "smtp.example", "imap.example", "user-x", "from@example.org", "box@example.org", "daily@example.org"} {
		if strings.Contains(string(raw), v) {
			t.Errorf("get_settings returns %s", v)
		}
	}
	if out["mail_account"] != true || out["mailbox"] != true || out["ai_replies_key"] != true || out["automation"] != "off" {
		t.Errorf("%v %v %v %v", out["mail_account"], out["mailbox"], out["ai_replies_key"], out["automation"])
	}
}

func TestEverySettingHasANameForThePerson(t *testing.T) {
	for _, k := range config.Keys {
		page := config.RuleFor(k.Name, &config.Config{}, &config.Config{}) == config.RulePage
		if named := settingNames[k.Name].label != ""; named == page {
			t.Errorf("%s: on its page only %v, named %v", k.Name, page, named)
		}
	}
	for name := range settingNames {
		if _, ok := config.LookupKey(name); !ok {
			t.Errorf("%s is not a setting", name)
		}
	}
}
