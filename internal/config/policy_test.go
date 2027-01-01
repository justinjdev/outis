// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRuleForEveryDirection(t *testing.T) {
	yes, no := true, false
	type set = func(*Config)
	none := func(*Config) {}
	regions := func(v ...string) set { return func(c *Config) { c.Options.Regions = v } }
	list := func(v string) set { return func(c *Config) { c.Options.BrokerList = v } }
	brokers := func(v ...string) set { return func(c *Config) { c.Options.ExcludedBrokers = v } }
	cats := func(v ...string) set { return func(c *Config) { c.Options.ExcludedCategories = v } }
	replies := func(v string) set { return func(c *Config) { c.Inbox.AccountReplies = v } }
	letters := func(v ...string) set { return func(c *Config) { c.AIReplies.Letters = v } }
	allow := func(v ...string) set { return func(c *Config) { c.AIReplies.Allow = v } }
	rate := func(n int) set { return func(c *Config) { c.Options.RateLimitMs = n } }
	daily := func(n int) set { return func(c *Config) { c.Options.DailySendLimit = n } }
	resend := func(n int) set { return func(c *Config) { c.Options.ResendAfterDays = n } }
	hours := func(n int) set { return func(c *Config) { c.Schedule.IntervalHours = n } }
	auto := func(n int) set { return func(c *Config) { c.Schedule.DailyLimit = n } }
	month := func(n float64) set { return func(c *Config) { c.AIReplies.MonthlyLimit = n } }
	checklist := func(on *bool, email bool) set {
		return func(c *Config) { c.Social.Enabled, c.Social.Email = on, email }
	}

	rows := []struct {
		name          string
		before, after set
		want          Rule
	}{
		{"options.template", none, func(c *Config) { c.Options.Template = "ccpa" }, RuleBox},
		{"options.template", func(c *Config) { c.Options.Template = "ccpa" }, none, RuleBox},
		{"options.template", none, func(c *Config) { c.Options.Template = "gdpr" }, RuleFree}, // blank is gdpr
		{"options.custom_template", none, func(c *Config) { c.Options.CustomTemplate = "Hi" }, RuleBox},
		{"options.custom_template", func(c *Config) { c.Options.CustomTemplate = "Hi" }, none, RuleBox},
		{"options.send_mode", none, func(c *Config) { c.Options.SendMode = "manual" }, RuleFree},
		{"options.send_mode", func(c *Config) { c.Options.SendMode = "Manual" }, none, RuleBox},
		{"options.send_mode", none, func(c *Config) { c.Options.SendMode = "smtp" }, RuleFree},
		{"options.dry_run", none, func(c *Config) { c.Options.DryRun = true }, RuleFree},
		{"options.dry_run", func(c *Config) { c.Options.DryRun = true }, none, RuleBox},

		{"options.rate_limit_ms", none, rate(3000), RuleFree},
		{"options.rate_limit_ms", none, rate(2000), RuleFree},
		{"options.rate_limit_ms", none, rate(1000), RuleBox},
		{"options.rate_limit_ms", rate(3000), rate(0), RuleBox},
		{"options.rate_limit_ms", rate(1000), rate(0), RuleFree},
		{"options.daily_send_limit", none, daily(100), RuleFree},
		{"options.daily_send_limit", none, daily(450), RuleFree},
		{"options.daily_send_limit", none, daily(451), RuleBox},
		{"options.daily_send_limit", daily(100), none, RuleBox},
		{"options.resend_after_days", none, resend(365), RuleFree},
		{"options.resend_after_days", none, resend(180), RuleFree},
		{"options.resend_after_days", none, resend(90), RuleBox},
		{"options.resend_after_days", resend(365), resend(0), RuleBox},
		{"options.resend_after_days", resend(90), resend(0), RuleFree},
		{"schedule.interval_hours", none, hours(12), RuleFree},
		{"schedule.interval_hours", none, hours(6), RuleFree},
		{"schedule.interval_hours", none, hours(1), RuleBox},
		{"schedule.interval_hours", hours(24), hours(0), RuleBox},
		{"schedule.interval_hours", hours(2), hours(0), RuleFree},
		{"schedule.daily_limit", none, auto(10), RuleFree},
		{"schedule.daily_limit", none, auto(50), RuleFree},
		{"schedule.daily_limit", none, auto(51), RuleBox},
		{"schedule.daily_limit", auto(10), auto(0), RuleBox},
		{"schedule.daily_limit", auto(100), auto(0), RuleFree},
		{"ai_replies.monthly_limit", none, month(5), RuleFree},
		{"ai_replies.monthly_limit", none, month(10), RuleFree},
		{"ai_replies.monthly_limit", none, month(10.5), RuleBox},
		{"ai_replies.monthly_limit", month(5), month(0), RuleBox},
		{"ai_replies.monthly_limit", month(20), month(0), RuleFree},

		{"options.broker_list", none, list("verified"), RuleBox}, // it has addresses full lacks
		{"options.broker_list", none, list("full"), RuleFree},
		{"options.broker_list", list("Verified"), none, RuleBox},
		{"options.regions", none, regions("eu"), RuleFree},
		{"options.regions", none, regions("eu", "us"), RuleFree},
		{"options.regions", none, regions("global"), RuleFree}, // "global" is every company
		{"options.regions", regions("eu", "us"), regions("US"), RuleFree},
		{"options.regions", regions("eu", "us"), regions("US", "EU"), RuleFree},
		{"options.regions", regions("eu"), regions("eu", "us"), RuleBox},
		{"options.regions", regions("eu"), regions("us"), RuleBox},
		{"options.regions", regions("eu"), none, RuleBox},
		{"options.regions", regions("eu"), regions("eu", "global"), RuleBox},
		{"options.excluded_brokers", none, brokers("acme"), RuleFree},
		{"options.excluded_brokers", brokers("Acme"), brokers("other", "acme"), RuleFree},
		{"options.excluded_brokers", brokers("acme", "other"), brokers("acme"), RuleBox},
		{"options.excluded_brokers", brokers("acme"), brokers("other"), RuleBox},
		{"options.excluded_categories", none, cats("requires-id"), RuleFree},
		{"options.excluded_categories", cats("requires-id"), cats("Requires-ID", "credit"), RuleFree},
		{"options.excluded_categories", cats("requires-id"), none, RuleBox},
		{"options.excluded_categories", cats("requires-id"), cats("credit"), RuleBox},

		{"options.no_local_law", none, func(c *Config) { c.Options.NoLocalLaw = true }, RuleBox},
		{"options.no_local_law", func(c *Config) { c.Options.NoLocalLaw = true }, none, RuleBox},
		{"options.no_update_check", none, func(c *Config) { c.Options.NoUpdateCheck = true }, RuleBox},
		{"options.no_update_check", func(c *Config) { c.Options.NoUpdateCheck = true }, none, RuleBox},
		{"options.minimal_details", none, func(c *Config) { c.Options.MinimalDetails = true }, RuleFree},
		{"options.minimal_details", func(c *Config) { c.Options.MinimalDetails = true }, none, RuleBox},
		{"options.full_details", none, func(c *Config) { c.Options.FullDetails = true }, RuleBox},
		{"options.full_details", func(c *Config) { c.Options.FullDetails = true }, none, RuleFree},
		{"options.english_copy", none, func(c *Config) { c.Options.EnglishCopy = []string{CopyRemoval} }, RuleBox},
		{"options.english_copy", func(c *Config) { c.Options.EnglishCopy = []string{CopyRemoval} }, none, RuleBox},
		{"options.english_copy", func(c *Config) { c.Options.EnglishCopy = []string{CopyRemoval, CopyComplaint} },
			func(c *Config) { c.Options.EnglishCopy = []string{CopyComplaint, CopyRemoval} }, RuleFree},
		{"options.followup", none, func(c *Config) { c.Options.FollowUp = true }, RuleBox},
		{"options.followup", func(c *Config) { c.Options.FollowUp = true }, none, RuleBox},
		{"options.ai_providers", none, func(c *Config) { c.Options.AIProviders = true }, RuleBox},
		{"options.ai_providers", func(c *Config) { c.Options.AIProviders = true }, none, RuleFree},
		{"options.form_reply_approved", none, func(c *Config) { c.Options.FormReplyApproved = "a" }, RuleBox},
		{"options.form_reply_approved", func(c *Config) { c.Options.FormReplyApproved = "a" }, func(c *Config) { c.Options.FormReplyApproved = "b" }, RuleBox},
		{"options.form_reply_approved", func(c *Config) { c.Options.FormReplyApproved = "a" }, none, RuleFree},

		{"schedule.enabled", none, func(c *Config) { c.Schedule.Enabled = true }, RuleBox},
		{"schedule.enabled", func(c *Config) { c.Schedule.Enabled = true }, none, RuleFree},
		{"schedule.send_requests", none, func(c *Config) { c.Schedule.SendRequests = true }, RuleBox},
		{"schedule.send_requests", func(c *Config) { c.Schedule.SendRequests = true }, none, RuleFree},

		{"inbox.enabled", none, func(c *Config) { c.Inbox.Enabled = true }, RuleBox},
		{"inbox.enabled", func(c *Config) { c.Inbox.Enabled = true }, none, RuleFree},
		{"inbox.auto_archive", none, func(c *Config) { c.Inbox.AutoArchive = true }, RuleBox},
		{"inbox.auto_archive", func(c *Config) { c.Inbox.AutoArchive = true }, none, RuleFree},
		{"inbox.folder", none, func(c *Config) { c.Inbox.Folder = "Brokers" }, RuleBox},
		{"inbox.folder", func(c *Config) { c.Inbox.Folder = "Brokers" }, none, RuleBox},
		{"inbox.folder", none, func(c *Config) { c.Inbox.Folder = "INBOX" }, RuleFree},
		{"inbox.archive_folder", none, func(c *Config) { c.Inbox.ArchiveFolder = "Done" }, RuleBox},
		{"inbox.archive_folder", func(c *Config) { c.Inbox.ArchiveFolder = "Done" }, none, RuleBox},
		{"inbox.archive_folder", none, func(c *Config) { c.Inbox.ArchiveFolder = "Outis" }, RuleFree},
		{"inbox.account_replies", none, replies(AccountRepliesLeave), RuleFree},
		{"inbox.account_replies", none, replies(AccountRepliesFolder), RuleFree},
		{"inbox.account_replies", none, replies(AccountRepliesRead), RuleBox},
		{"inbox.account_replies", replies(AccountRepliesLeave), none, RuleBox},

		{"social.enabled", checklist(&no, false), checklist(&yes, false), RuleFree},
		{"social.enabled", checklist(&no, true), checklist(&yes, true), RuleBox},
		{"social.enabled", checklist(&no, true), checklist(&yes, false), RuleFree},
		{"social.enabled", checklist(&yes, true), checklist(&no, true), RuleFree},
		{"social.enabled", checklist(nil, true), checklist(&yes, true), RuleFree}, // never asked counts as on
		{"social.email", none, checklist(nil, true), RuleBox},
		{"social.email", checklist(nil, true), none, RuleFree},
		{"social.categories", none, func(c *Config) { c.Social.Categories = []string{"dating"} }, RuleFree},
		{"social.categories", func(c *Config) { c.Social.Categories = []string{"dating"} }, none, RuleFree},

		{"ai_replies.on", none, func(c *Config) { c.AIReplies.On = true }, RuleBox},
		{"ai_replies.on", func(c *Config) { c.AIReplies.On = true }, none, RuleFree},
		{"ai_replies.letters", none, letters("a"), RuleBox},
		{"ai_replies.letters", letters("a", "b"), letters("b"), RuleFree},
		{"ai_replies.letters", letters("a", "b"), letters("b", "a"), RuleFree},
		{"ai_replies.letters", letters("a", "b"), letters("b", "c"), RuleBox},
		{"ai_replies.allow", none, allow("phone"), RuleBox},
		{"ai_replies.allow", allow("phone", "other_emails"), allow("phone"), RuleFree},
		{"ai_replies.allow", allow("phone"), allow("other_emails"), RuleBox},
		{"ai_replies.no_daily_email", none, func(c *Config) { c.AIReplies.NoDailyEmail = true }, RuleBox},
		{"ai_replies.no_daily_email", func(c *Config) { c.AIReplies.NoDailyEmail = true }, none, RuleBox},
	}
	covered := map[string]bool{}
	for _, r := range rows {
		covered[r.name] = true
		before, after := &Config{}, &Config{}
		r.before(before)
		r.after(after)
		if got := RuleFor(r.name, before, after); got != r.want {
			t.Errorf("%s: %+v -> %+v = %v, want %v", r.name, before, after, got, r.want)
		}
		if got := RuleFor(r.name, after, after); got != RuleFree {
			t.Errorf("%s: no change = %v, want RuleFree", r.name, got)
		}
	}

	pageOnly := []string{
		"email.from", "email.smtp.host", "email.smtp.port", "email.smtp.username", "email.smtp.password", "email.smtp.auth", "email.smtp.use_tls",
		"inbox.provider", "inbox.server", "inbox.port", "inbox.email", "inbox.password", "inbox.auth", "inbox.auth_server_id",
		"options.broker_file", "ai_replies.api_key", "ai_replies.daily_to", "passphrase_protected",
		"profiles", "schedule.all_brokers", "options.notices_seen",
	}
	full := &Config{}
	full.Email.From, full.Options.BrokerFile = "a@example.org", "/x"
	for _, name := range pageOnly {
		covered[name] = true
		if RuleFor(name, &Config{}, full) != RulePage || RuleFor(name, full, &Config{}) != RulePage {
			t.Errorf("%s must be changed on its page, in both directions", name)
		}
	}
	for name := range rules {
		if !covered[name] {
			t.Errorf("%s has a rule but no row in this test", name)
		}
	}
}

// Outis multiplies these into a time.Duration, which wraps for huge values, so
// "longer" can mean no wait at all.
func TestRuleForOutOfRangeNumbersAsks(t *testing.T) {
	resend := func(n int) *Config { return &Config{Options: Options{ResendAfterDays: n}} }
	rate := func(n int) *Config { return &Config{Options: Options{RateLimitMs: n}} }
	daily := func(n int) *Config { return &Config{Options: Options{DailySendLimit: n}} }
	auto := func(n int) *Config { return &Config{Schedule: Schedule{DailyLimit: n}} }
	month := func(n float64) *Config { return &Config{AIReplies: AIReplies{MonthlyLimit: n}} }
	for _, r := range []struct {
		name          string
		before, after *Config
		want          Rule
	}{
		{"options.resend_after_days", resend(0), resend(202163959358895), RuleBox},
		{"options.resend_after_days", resend(365), resend(200000), RuleBox},
		{"options.resend_after_days", resend(365), resend(3651), RuleBox},
		{"options.resend_after_days", resend(365), resend(3650), RuleFree},
		{"options.resend_after_days", resend(200000), resend(3650), RuleBox}, // what it was before can't be trusted either
		{"options.resend_after_days", resend(200000), resend(200000), RuleFree},
		{"options.rate_limit_ms", rate(0), rate(9300000000000), RuleBox},
		{"options.rate_limit_ms", rate(0), rate(3600001), RuleBox},
		{"options.rate_limit_ms", rate(0), rate(3600000), RuleFree},
		{"options.rate_limit_ms", rate(1000), rate(-1), RuleBox},
		{"options.daily_send_limit", daily(900), daily(-1), RuleBox},
		{"options.daily_send_limit", daily(20000), daily(10001), RuleBox},
		{"schedule.daily_limit", auto(900), auto(-1), RuleBox},
		{"ai_replies.monthly_limit", month(20), month(-1), RuleBox},
		{"ai_replies.monthly_limit", month(5000), month(1001), RuleBox},
		{"ai_replies.monthly_limit", month(20), month(math.NaN()), RuleBox},
	} {
		if got := RuleFor(r.name, r.before, r.after); got != r.want {
			t.Errorf("%s: %+v %+v -> %+v %+v = %v, want %v", r.name, r.before.Options, r.before.AIReplies, r.after.Options, r.after.AIReplies, got, r.want)
		}
	}
	hours := func(n int) *Config { return &Config{Schedule: Schedule{IntervalHours: n}} }
	if RuleFor("schedule.interval_hours", hours(24), hours(1<<62)) != RuleBox {
		t.Error("an interval that isn't a choice means 6 hours, which is shorter than 24")
	}
}

// Turning these off lets a cycle write again to companies that answered, or
// stops it seeing that they did.
func TestRuleForWhatHoldsLettersBack(t *testing.T) {
	for _, r := range []struct {
		name    string
		on, off func(*Config)
	}{
		{"inbox.enabled", func(c *Config) { c.Inbox.Enabled = true }, func(c *Config) {}},
		{"ai_replies.on", func(c *Config) { c.AIReplies.On = true }, func(c *Config) {}},
		{"ai_replies.letters", func(c *Config) { c.AIReplies.Letters = []string{"a", "b"} }, func(c *Config) { c.AIReplies.Letters = []string{"a"} }},
		{"ai_replies.monthly_limit", func(c *Config) { c.AIReplies.MonthlyLimit = 20 }, func(c *Config) { c.AIReplies.MonthlyLimit = 5 }},
	} {
		for _, s := range []struct {
			what          string
			before, after Schedule
			want          Rule
		}{
			{"cycles send", Schedule{SendRequests: true}, Schedule{SendRequests: true}, RuleBox},
			{"one profile approved it", Schedule{AllBrokers: []string{"a"}}, Schedule{AllBrokers: []string{"a"}}, RuleBox},
			{"sending starts with it", Schedule{}, Schedule{SendRequests: true}, RuleBox},
			{"sending stops with it", Schedule{SendRequests: true}, Schedule{}, RuleFree},
			{"cycles only read", Schedule{Enabled: true}, Schedule{Enabled: true}, RuleFree},
		} {
			before, after := &Config{Schedule: s.before}, &Config{Schedule: s.after}
			r.on(before)
			r.off(after)
			if got := RuleFor(r.name, before, after); got != s.want {
				t.Errorf("%s off, %s = %v, want %v", r.name, s.what, got, s.want)
			}
			if got := RuleFor(r.name, after, after); got != RuleFree {
				t.Errorf("%s unchanged, %s = %v, want RuleFree", r.name, s.what, got)
			}
		}
	}
}

func TestEverySettingHasARule(t *testing.T) {
	known := ExemptKeys()
	for _, k := range Keys {
		known = append(known, k.Name)
	}
	for _, name := range known {
		if _, ok := rules[name]; !ok {
			t.Errorf("%s has no rule: decide in policy.go whether Claude may change it freely, must ask, or can't", name)
		}
	}
	for name := range rules {
		if !slices.Contains(known, name) {
			t.Errorf("policy.go has a rule for %s, which is not a setting", name)
		}
	}
	for _, name := range exemptKeys {
		if RuleFor(name, &Config{}, &Config{}) != RulePage {
			t.Errorf("%s has no Key to change it with, so it must be RulePage", name)
		}
	}
}

func TestRuleForUnknownNameAsks(t *testing.T) {
	var zero Rule
	if zero != RuleBox {
		t.Error("the zero Rule must be RuleBox")
	}
	for _, name := range []string{"", "no.such.setting", "Options.Dry_Run"} {
		if got := RuleFor(name, &Config{}, &Config{}); got != RuleBox {
			t.Errorf("%q = %v, want RuleBox", name, got)
		}
	}
}

func TestRuleForWithoutAConfig(t *testing.T) {
	if got := RuleFor("options.daily_send_limit", nil, &Config{Options: Options{DailySendLimit: 900}}); got != RuleBox {
		t.Errorf("raising the limit with no config yet = %v, want RuleBox", got)
	}
	if got := RuleFor("options.dry_run", nil, &Config{Options: Options{DryRun: true}}); got != RuleFree {
		t.Errorf("dry run with no config yet = %v, want RuleFree", got)
	}
}

func TestNoKeyReadsASecret(t *testing.T) {
	const secret = "made-up-secret"
	c := &Config{Profiles: []NamedProfile{{ID: "a", Mail: &MailConfig{Email: &EmailConfig{}, Inbox: &InboxConfig{}}}}}
	c.eachSecret(func(p *string) { *p = secret })
	if c.Email.SMTP.Password != secret || c.AIReplies.APIKey != secret {
		t.Fatal("the secrets were not filled in")
	}
	for _, k := range Keys {
		if strings.Contains(k.Get(c), secret) {
			t.Errorf("%s: Get returns a secret", k.Name)
		}
		if strings.Contains(k.Name, "password") || strings.Contains(k.Name, "api_key") {
			t.Errorf("%s holds a secret and must stay in exemptKeys", k.Name)
		}
	}
}

func TestUnknownBrokers(t *testing.T) {
	known := func(id string) bool { return slices.Contains([]string{"acme", "Foo Bar"}, id) }
	got := UnknownBrokers([]string{" acme ", "Foo Bar", "nope", "", "Nope", "other"}, known)
	if want := []string{"nope", "other"}; !reflect.DeepEqual(got, want) {
		t.Errorf("unknown = %q, want %q", got, want)
	}
	if got := UnknownBrokers([]string{"acme"}, known); got != nil {
		t.Errorf("all known, got %q", got)
	}
}
