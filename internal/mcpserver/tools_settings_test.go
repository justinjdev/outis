// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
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
	messages []string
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
		"options.nope": "no setting", "options.daily_send_limit": "whole number",
	} {
		if _, problem := c.call(t, "change_settings", set("options.minimal_details", "true", name, "x")); !strings.Contains(problem, want) {
			t.Errorf("%s: %s", name, problem)
		}
	}
	if _, problem := c.call(t, "change_settings", set("options.excluded_brokers", "won")); !strings.Contains(problem, "no company") {
		t.Errorf("a misspelled company: %s", problem)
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
				if asked := len(c.messages) == 1; asked != sends {
					t.Errorf("cycles send: %v, asked: %v", sends, asked)
				}
			}
			if len(c.messages) == 1 && !strings.Contains(c.messages[0], "write again to a company that already answered") {
				t.Errorf("it doesn't say why: %s", c.messages[0])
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
	if len(pendingRows(t, s)) != 0 || len(c.messages) != 1 || !strings.Contains(c.messages[0], "write to 2 companies, up to 30 emails a day") {
		t.Errorf("boxes: %q", c.messages)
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

	old := canSchedule
	t.Cleanup(func() { canSchedule = old })
	canSchedule = func(*actions.Env) error { return nil }
	c.word = "Don't save"
	if out, _ := c.call(t, "change_settings", m{"automation": "computer"}); out["declined"] != true || len(c.messages) != 2 || !strings.Contains(c.messages[1], "even when Outis is closed") {
		t.Errorf("the computer's scheduler: %v, %q", out, c.messages)
	}
	s.demo = &demoState{}
	if _, problem := c.call(t, "change_settings", m{"automation": "computer"}); !strings.Contains(problem, "demo") {
		t.Errorf("in the demo: %s", problem)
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
