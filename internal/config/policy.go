// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"cmp"
	"slices"
	"strings"

	"github.com/justinjdev/outis/internal/broker"
)

// Rule says what changing a setting from outside the web app takes.
type Rule int

const (
	RuleBox  Rule = iota // the person must say yes first; the zero value, so a forgotten setting asks
	RuleFree             // it sends and tells no more than before
	RulePage             // only on its web page
)

// DefaultResendAfterDays is what a blank options.resend_after_days means; a
// test keeps it equal to history.ConfirmedRecheck, which config can't import.
const DefaultResendAfterDays = 180

// change decides the rule for one setting's change.
type change func(before, after *Config) Rule

// rules is the decision for every setting in Keys and exemptKeys. Values are
// compared as they take effect, so blank and the default it stands for are the
// same, and a setting that stays the same is free.
var rules = map[string]change{
	// These say where mail and the saved password go, or hold a secret.
	"email.from":           onPage,
	"email.smtp.host":      onPage,
	"email.smtp.port":      onPage,
	"email.smtp.username":  onPage,
	"email.smtp.password":  onPage,
	"email.smtp.auth":      onPage,
	"email.smtp.use_tls":   onPage,
	"inbox.provider":       onPage,
	"inbox.server":         onPage,
	"inbox.port":           onPage,
	"inbox.email":          onPage,
	"inbox.password":       onPage,
	"inbox.auth":           onPage,
	"inbox.auth_server_id": onPage, // decides which replies count as really from the company
	"passphrase_protected": onPage,
	"options.broker_file":  onPage, // a list could name any address as a company's
	"ai_replies.api_key":   onPage,
	"ai_replies.daily_to":  onPage, // the daily email goes there

	// These are not settings, and have their own way to change.
	"profiles":             onPage, // people's details and their own mail accounts
	"schedule.all_brokers": onPage, // an approval given while seeing how many companies it covers
	"options.notices_seen": onPage, // what the person has dismissed

	// Free one way: fewer emails, or later ones.
	"options.dry_run":           freeOn(func(c *Config) bool { return c.Options.DryRun }),
	"options.send_mode":         freeOn((*Config).IsManualSend),
	"options.daily_send_limit":  freeDown(DefaultDailySendLimit, maxDailyLimit, func(c *Config) int { return c.Options.DailySendLimit }),
	"options.rate_limit_ms":     freeUp(DefaultRateLimitMs, maxRateLimitMs, func(c *Config) int { return c.Options.RateLimitMs }),
	"options.resend_after_days": freeUp(DefaultResendAfterDays, maxResendAfterDays, func(c *Config) int { return c.Options.ResendAfterDays }),
	"schedule.enabled":          freeOff(func(c *Config) bool { return c.Schedule.Enabled }),
	"schedule.send_requests":    freeOff(func(c *Config) bool { return c.Schedule.SendRequests }),
	"schedule.interval_hours":   freeUp(DefaultIntervalHours, slices.Max(IntervalChoices), func(c *Config) int { return c.Schedule.Hours() }),
	// not AutoDailyLimit: options.daily_send_limit caps that, and would hide a raise
	"schedule.daily_limit": freeDown(DefaultAutoDailyLimit, maxDailyLimit, func(c *Config) int { return c.Schedule.DailyLimit }),

	// Free one way: fewer companies.
	"options.regions":             freeFewer(regionsInEffect),
	"options.excluded_brokers":    freeMore(func(c *Config) map[string]bool { return broker.Set(c.Options.ExcludedBrokers) }),
	"options.excluded_categories": freeMore(func(c *Config) map[string]bool { return broker.Set(c.Options.ExcludedCategories) }),
	"options.ai_providers":        freeOff(func(c *Config) bool { return c.Options.AIProviders }),

	// Free one way: fewer details, or less done with replies.
	"options.minimal_details":     freeOn(func(c *Config) bool { return c.Options.MinimalDetails }),
	"options.full_details":        freeOff(func(c *Config) bool { return c.Options.FullDetails }),
	"options.form_reply_approved": freeTo("", func(c *Config) string { return c.Options.FormReplyApproved }),
	"inbox.auto_archive":          freeOff(func(c *Config) bool { return c.Inbox.AutoArchive }),
	"inbox.account_replies":       freeTo(AccountRepliesLeave, func(c *Config) string { return c.Inbox.AccountRepliesMode() }),
	"ai_replies.allow":            freeFewer(func(c *Config) map[string]bool { return exactSet(c.AIReplies.Allow) }),
	"social.enabled":              socialEnabled,
	"social.email":                freeOff(func(c *Config) bool { return c.Social.Email }),

	// Free one way, unless cycles send: these hold a second letter back from a
	// company that answered (aireply.Holding), or are how its answer is seen.
	"inbox.enabled":            askWhileSending(freeOff(func(c *Config) bool { return c.Inbox.Enabled })),
	"ai_replies.on":            askWhileSending(freeOff(func(c *Config) bool { return c.AIReplies.On })),
	"ai_replies.letters":       askWhileSending(freeFewer(func(c *Config) map[string]bool { return exactSet(c.AIReplies.Letters) })),
	"ai_replies.monthly_limit": askWhileSending(freeDown(DefaultAIMonthlyLimit, maxAIMonthlyLimit, func(c *Config) float64 { return c.AIReplies.MonthlyLimit })),

	// Free: only what a page shows.
	"social.categories": func(_, _ *Config) Rule { return RuleFree },

	// Any change asks.
	// verified is no subset of full: some companies have an address or reach more countries only there
	"options.broker_list":       ask(func(c *Config) bool { return strings.EqualFold(c.Options.BrokerList, "verified") }),
	"options.template":          ask(func(c *Config) string { return cmp.Or(c.Options.Template, "gdpr") }),
	"options.custom_template":   ask(func(c *Config) string { return c.Options.CustomTemplate }),
	"options.no_local_law":      ask(func(c *Config) bool { return c.Options.NoLocalLaw }),
	"options.no_update_check":   ask(func(c *Config) bool { return c.Options.NoUpdateCheck }), // silence would hide a fix; on, it asks GitHub
	"options.followup":          ask(func(c *Config) bool { return c.Options.FollowUp }),
	"options.english_copy":      ask(englishCopies),
	"inbox.folder":              ask(func(c *Config) string { return inboxInEffect(c).Folder }),
	"inbox.archive_folder":      ask(func(c *Config) string { return inboxInEffect(c).ArchiveFolder }),
	"ai_replies.no_daily_email": ask(func(c *Config) bool { return c.AIReplies.NoDailyEmail }), // silence would hide replies that need the person
}

// RuleFor says what changing the setting name from before to after takes. name
// is its config.yaml path; an unknown one asks. A nil config is an empty one.
func RuleFor(name string, before, after *Config) Rule {
	rule, ok := rules[name]
	if !ok {
		return RuleBox
	}
	return rule(cmp.Or(before, &Config{}), cmp.Or(after, &Config{}))
}

func onPage(_, _ *Config) Rule { return RulePage }

func freeIf(free bool) Rule {
	if free {
		return RuleFree
	}
	return RuleBox
}

func ask[T comparable](get func(*Config) T) change {
	return func(before, after *Config) Rule { return freeIf(get(before) == get(after)) }
}

func freeTo[T comparable](v T, get func(*Config) T) change {
	return func(before, after *Config) Rule { return freeIf(get(after) == v || get(before) == get(after)) }
}

func freeOn(get func(*Config) bool) change  { return freeTo(true, get) }
func freeOff(get func(*Config) bool) change { return freeTo(false, get) }

func freeDown[T int | float64](def, most T, get func(*Config) T) change {
	return number(def, most, get, func(before, after T) bool { return after <= before })
}

func freeUp[T int | float64](def, most T, get func(*Config) T) change {
	return number(def, most, get, func(before, after T) bool { return after >= before })
}

// number compares two amounts, 0 meaning def. One outside 0 to most, which a
// hand-edited file can hold, always asks: a huge wait wraps to none at all.
func number[T int | float64](def, most T, get func(*Config) T, free func(before, after T) bool) change {
	return func(before, after *Config) Rule {
		b, a := get(before), get(after)
		if a == b {
			return RuleFree
		}
		inRange := a >= 0 && a <= most && b >= 0 && b <= most // false for NaN too
		if !inRange {
			return RuleBox
		}
		return freeIf(free(cmp.Or(b, def), cmp.Or(a, def)))
	}
}

// askWhileSending takes back rule's free direction while cycles write to
// companies. A change that is free both ways is no change.
func askWhileSending(rule change) change {
	return func(before, after *Config) Rule {
		if after.Schedule.Sends() && rule(after, before) != RuleFree {
			return RuleBox
		}
		return rule(before, after)
	}
}

// freeFewer is free when nothing was added, freeMore when nothing was taken out.
func freeFewer(get func(*Config) map[string]bool) change {
	return func(before, after *Config) Rule { return freeIf(within(get(after), get(before))) }
}

func freeMore(get func(*Config) map[string]bool) change {
	return func(before, after *Config) Rule { return freeIf(within(get(before), get(after))) }
}

func within(part, whole map[string]bool) bool {
	for v := range part {
		if !whole[v] {
			return false
		}
	}
	return true
}

// socialEnabled asks when it brings account deletion emails back with it.
func socialEnabled(before, after *Config) Rule {
	return freeIf(!after.Social.On() || before.Social.On() || !after.Social.Email)
}

// exactSet keeps case, for values the app compares exactly.
func exactSet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, s := range items {
		set[s] = true
	}
	return set
}

// regionsInEffect follows broker.InRegions: none, or "global", is every region.
func regionsInEffect(c *Config) map[string]bool {
	set := broker.Set(c.Options.Regions)
	if len(set) == 0 || set["global"] {
		return broker.Set(broker.KnownRegions)
	}
	return set
}

func englishCopies(c *Config) string {
	return strings.Join(slices.DeleteFunc(slices.Clone(EnglishCopyKinds), func(k string) bool { return !c.Options.EnglishCopyFor(k) }), ",")
}

func inboxInEffect(c *Config) InboxConfig {
	in := c.Inbox
	ApplyInboxDefaults(&in)
	return in
}

// UnknownBrokers lists the ids that known doesn't recognise, as written and
// without repeats. The Key for options.excluded_brokers has no broker list, so
// whoever sets it checks here first: a misspelled company would still be
// written to.
func UnknownBrokers(ids []string, known func(id string) bool) []string {
	var unknown []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || known(id) || slices.ContainsFunc(unknown, func(u string) bool { return strings.EqualFold(u, id) }) {
			continue
		}
		unknown = append(unknown, id)
	}
	return unknown
}
