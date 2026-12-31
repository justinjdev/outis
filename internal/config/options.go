// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"strings"
	"time"
)

// Letter kinds options.english_copy accepts.
const (
	CopyRemoval   = "removal"
	CopyFollowUp  = "followup"
	CopyComplaint = "complaint"
)

// EnglishCopyKinds is every valid options.english_copy entry.
var EnglishCopyKinds = []string{CopyRemoval, CopyFollowUp, CopyComplaint}

// EnglishCopyFor reports whether kind is listed; the feature is off by default.
func (o Options) EnglishCopyFor(kind string) bool { return slices.Contains(o.EnglishCopy, kind) }

// ResendRecheck is ResendAfterDays as a duration; 0 lets the history package
// pick its default.
func (o Options) ResendRecheck() time.Duration {
	return time.Duration(o.ResendAfterDays) * 24 * time.Hour
}

// Options are the sending and broker-selection settings.
type Options struct {
	Template string `yaml:"template"` // gdpr, generic, a US state law template (see StateLaws), a local-law template (incl. ukgdpr) or custom
	// NoLocalLaw keeps the GDPR letter for profiles in the US or in a country
	// that has its own law template (see RequestTemplate).
	NoLocalLaw bool `yaml:"no_local_law,omitempty"`
	// MinimalDetails sends only name, email and country in the letters; a broker
	// that needs more will say so.
	MinimalDetails bool `yaml:"minimal_details,omitempty"`
	// FullDetails gives every company the whole profile. Off, a US profile's
	// letters carry only name, email addresses, city, state and ZIP, except those to the
	// companies behind the people-search sites (broker.OperatorIDs).
	FullDetails bool `yaml:"full_details,omitempty"`
	// FollowUp sends a short follow-up letter, instead of repeating the request,
	// to a broker that has not replied at all once the legal deadline of its
	// last GDPR, UK GDPR or KVKK request, or the 30 days asked for in its last
	// Australian one, has passed. Default off.
	FollowUp bool `yaml:"followup,omitempty"`
	// EnglishCopy lists the letter kinds that carry the English version after
	// the local text when the letter is not written in English. Empty (the
	// default) means none.
	EnglishCopy []string `yaml:"english_copy,omitempty"`
	// AIProviders opts in to the ai-provider brokers (OpenAI, Anthropic and
	// the like). Off by default: most users never used these services and a
	// sent letter cannot be recalled.
	AIProviders bool `yaml:"ai_providers,omitempty"`
	// NoticesSeen lists the one-off notices the user has dismissed.
	NoticesSeen []string `yaml:"notices_seen,omitempty"`
	// FormReplyApproved identifies the wording of the reply to "use our web
	// form" that the person read and approved. Empty, or another wording's, and
	// no such reply is sent.
	FormReplyApproved string `yaml:"form_reply_approved,omitempty"`
	// CustomTemplate is the body of the user-written "custom" template (Go
	// text/template with the built-in fields); an optional first line
	// "Subject: ..." sets the subject. Used when Template is "custom".
	CustomTemplate string `yaml:"custom_template,omitempty"`
	// SendMode is "" or "smtp" (Delistd sends over the SMTP account) or "manual":
	// Delistd renders the emails for you to send and record with `mark-sent`,
	// and needs no email: block, for people who won't share mailbox credentials.
	SendMode    string `yaml:"send_mode,omitempty"`
	DryRun      bool   `yaml:"dry_run,omitempty"` // render only, send nothing
	RateLimitMs int    `yaml:"rate_limit_ms"`     // pause between emails
	// DailySendLimit caps sends per rolling 24h to stay under the provider's
	// limit; 0 means DefaultDailySendLimit. --ignore-daily-limit bypasses it.
	DailySendLimit int `yaml:"daily_send_limit,omitempty"`
	// ResendAfterDays is how long a broker that confirmed deletion or holds no
	// data is left alone before a re-check; 0 means 180. Brokers still waiting
	// on a reply are not asked again for 31 days regardless.
	ResendAfterDays int `yaml:"resend_after_days,omitempty"`
	// BrokerList is "" or "full" (the default) or "verified"
	// (data/brokers-verified.yaml). `send --list` overrides it; BrokerFile and
	// --brokers win over it.
	BrokerList string `yaml:"broker_list,omitempty"`
	// BrokerFile points the commands that send at your own list, like the
	// global --brokers flag (which still wins) and ahead of BrokerList.
	BrokerFile      string   `yaml:"broker_file,omitempty"`
	Regions         []string `yaml:"regions,omitempty"`          // restrict to these regions
	ExcludedBrokers []string `yaml:"excluded_brokers,omitempty"` // by ID or name
	// ExcludedCategories skips brokers by category (case-insensitive), e.g.
	// requires-id for those that demand an ID document.
	ExcludedCategories []string `yaml:"excluded_categories,omitempty"`
}

// IsManualSend reports whether Delistd only renders the emails and never
// transmits them.
func (c *Config) IsManualSend() bool {
	return strings.EqualFold(c.Options.SendMode, "manual")
}

// Pipeline holds the browser-automation settings.
type Pipeline struct {
	// BrowserHeadless is a pointer so an explicit false survives loading;
	// read it through Headless().
	BrowserHeadless   *bool `yaml:"browser_headless,omitempty"`
	BrowserTimeoutSec int   `yaml:"browser_timeout_sec"` // per browser operation
}

// Headless is the effective setting: true unless the config says false.
func (p Pipeline) Headless() bool { return p.BrowserHeadless == nil || *p.BrowserHeadless }

// Schedule is the in-app fallback for automated cycles when no OS job is installed.
type Schedule struct {
	// Enabled makes a running `delistd serve` run a cycle every 6 hours. It is
	// ignored while the OS job is installed.
	Enabled bool `yaml:"enabled,omitempty"`
	// IntervalHours is how often a cycle runs, in every mode: one of
	// IntervalChoices, 0 meaning the default of 6. An installed OS job keeps
	// its old slots until `delistd schedule install` runs again.
	IntervalHours int `yaml:"interval_hours,omitempty"`
	// SendRequests makes a cycle also email every broker in scope that is due,
	// hundreds of them for most people. Off, a cycle only reads the mailbox.
	SendRequests bool `yaml:"send_requests,omitempty"`
	// AllBrokers lists the profiles whose person approved, on the Letters page,
	// writing to every broker but the people-search operators, whose letters
	// they send one by one.
	AllBrokers []string `yaml:"all_brokers,omitempty"`
	// DailyLimit is the most emails cycles send in a day, under
	// options.daily_send_limit; 0 means DefaultAutoDailyLimit.
	DailyLimit int `yaml:"daily_limit,omitempty"`
}

// DefaultAutoDailyLimit is far below what providers allow: hundreds of similar
// emails in a day can get a personal account paused.
const DefaultAutoDailyLimit = 50

// Sends reports whether a cycle emails brokers for any profile.
func (s Schedule) Sends() bool { return s.SendRequests || len(s.AllBrokers) > 0 }

// SendsFor reports whether a cycle emails brokers for this profile.
func (s Schedule) SendsFor(profileID string) bool {
	return s.SendRequests || slices.Contains(s.AllBrokers, profileID)
}

// Forget drops a removed profile's approval, so a new one that takes its ID
// starts without it.
func (s *Schedule) Forget(profileID string) {
	s.AllBrokers = slices.DeleteFunc(slices.Clone(s.AllBrokers), func(id string) bool { return strings.EqualFold(id, profileID) })
}

// AutoDailyLimit is the most emails cycles may send in a day from one mailbox.
func (c *Config) AutoDailyLimit() int {
	limit, most := c.Schedule.DailyLimit, c.Options.DailySendLimit
	if limit <= 0 {
		limit = DefaultAutoDailyLimit
	}
	if most <= 0 {
		most = DefaultDailySendLimit
	}
	return min(limit, most)
}

// IntervalChoices are the hours between cycles that fit evenly into a day,
// so the OS job's slots land on the same times every day.
var IntervalChoices = []int{1, 2, 3, 4, 6, 8, 12, 24}

// DefaultIntervalHours is six rather than 24: the send cap is a rolling 24h
// window, so a run exactly a day after the last one sends nothing.
const DefaultIntervalHours = 6

// Hours is the hours between cycles; a value that is not one of
// IntervalChoices means the default.
func (s Schedule) Hours() int {
	if !slices.Contains(IntervalChoices, s.IntervalHours) {
		return DefaultIntervalHours
	}
	return s.IntervalHours
}
