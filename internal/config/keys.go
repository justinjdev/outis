// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/mail"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/social"
)

// BuiltinTemplates are the request templates that ship with Outis
// (internal/template/templates); options.template also accepts "custom".
var BuiltinTemplates = func() []string {
	t := []string{"gdpr", "ccpa", "cpa", "tdpsa", "generic"}
	for _, l := range StateLaws {
		if !slices.Contains(t, l.ID) {
			t = append(t, l.ID)
		}
	}
	for _, l := range LocalLaws {
		t = append(t, l.ID)
	}
	return t
}()

// KeyType says how a registry key's value is written on the command line.
type KeyType string

const (
	KeyString KeyType = "string"
	KeyInt    KeyType = "int"
	KeyBool   KeyType = "bool"
	KeyList   KeyType = "list" // comma-separated
	KeyNumber KeyType = "number"
)

// Key is one user-editable config.yaml setting, addressed by its dotted
// path. The Settings parity test works from this list,
// so a new setting is either added here or on exemptKeys. Either way it also
// needs a rule in policy.go.
type Key struct {
	Name string
	Type KeyType
	Help string
	Get  func(*Config) string
	// Set parses and checks value, then stores it; the config is untouched
	// on error.
	Set func(*Config, string) error
}

// Keys is every setting a person can change.
var Keys = []Key{
	enumKey("options.template", "Request template: "+strings.Join(BuiltinTemplates, ", ")+" or custom", func(c *Config) *string { return &c.Options.Template }, false,
		append(slices.Clone(BuiltinTemplates), "custom"), func(c *Config, v string) error {
			if v == "custom" && strings.TrimSpace(c.Options.CustomTemplate) == "" {
				return fmt.Errorf("set options.custom_template first, or pick a built-in template")
			}
			return nil
		}),
	textKey("options.custom_template", "Text of your own template (used when options.template is custom)", func(c *Config) *string { return &c.Options.CustomTemplate }),
	enumKey("options.send_mode", "smtp (Outis sends) or manual (you send the rendered emails yourself); empty is smtp", func(c *Config) *string { return &c.Options.SendMode }, true,
		[]string{"smtp", "manual"}, nil),
	boolKey("options.dry_run", "Render the emails but send nothing", func(c *Config) *bool { return &c.Options.DryRun }),
	intKey("options.rate_limit_ms", "Pause between emails in milliseconds; 0 means the default (2000)", func(c *Config) *int { return &c.Options.RateLimitMs }, 0, maxRateLimitMs),
	intKey("options.daily_send_limit", "Most emails sent in a rolling 24 hours", func(c *Config) *int { return &c.Options.DailySendLimit }, 1, maxDailyLimit),
	intKey("options.resend_after_days", "Days before re-sending to a broker that confirmed deletion or holds no data; 0 means 180", func(c *Config) *int { return &c.Options.ResendAfterDays }, 0, maxResendAfterDays),
	enumKey("options.broker_list", "full (all brokers) or verified (hand-checked subset); empty is full", func(c *Config) *string { return &c.Options.BrokerList }, true,
		[]string{"full", "verified"}, nil),
	stringKey("options.broker_file", "Path to your own broker list", func(c *Config) *string { return &c.Options.BrokerFile }, func(v string) error {
		if _, err := os.Stat(v); err != nil {
			return fmt.Errorf("can't read %s: %w", v, err)
		}
		return nil
	}),
	listKey("options.regions", "Only send to these regions ("+strings.Join(broker.KnownRegions, ", ")+"); empty means all", func(c *Config) *[]string { return &c.Options.Regions }, true,
		func(v string) error {
			if !slices.Contains(broker.KnownRegions, v) {
				return fmt.Errorf("unknown region %q (use %s)", v, strings.Join(broker.KnownRegions, ", "))
			}
			return nil
		}),
	listKey("options.excluded_brokers", "Brokers to skip, by id or name", func(c *Config) *[]string { return &c.Options.ExcludedBrokers }, false, nil),
	listKey("options.excluded_categories", "Broker categories to skip, e.g. requires-id", func(c *Config) *[]string { return &c.Options.ExcludedCategories }, true, nil),

	boolKey("options.no_local_law", "Keep the GDPR letter even for a profile in a country or US state with its own privacy law", func(c *Config) *bool { return &c.Options.NoLocalLaw }),
	boolKey("options.minimal_details", "Letters carry only name, email and country, no address, phone or date of birth", func(c *Config) *bool { return &c.Options.MinimalDetails }),
	boolKey("options.full_details", "Give every company your whole profile; off, US letters to companies other than the people-search ones carry name, email addresses, city, state and ZIP", func(c *Config) *bool { return &c.Options.FullDetails }),
	englishCopyKey(),
	boolKey("options.followup", "Send a short follow-up letter, not a repeat, to a broker that never replied once its legal deadline has passed", func(c *Config) *bool { return &c.Options.FollowUp }),

	boolKey("options.ai_providers", "Also send the GDPR letter to AI companies (category ai-provider), which are skipped by default", func(c *Config) *bool { return &c.Options.AIProviders }),
	boolKey("options.no_update_check", "Don't look once a day whether a newer Outis is out", func(c *Config) *bool { return &c.Options.NoUpdateCheck }),

	boolKey("schedule.enabled", "Let a running web app run a cycle on the interval below", func(c *Config) *bool { return &c.Schedule.Enabled }),
	scheduleIntervalKey(),
	boolKey("schedule.send_requests", "Automatic cycles also email every broker in scope that is due; off, they only check the mailbox", func(c *Config) *bool { return &c.Schedule.SendRequests }),

	intKey("schedule.daily_limit", "Most emails automatic cycles send in a day; 0 means 50", func(c *Config) *int { return &c.Schedule.DailyLimit }, 0, maxDailyLimit),

	stringKey("email.from", "Address removal requests are sent from", func(c *Config) *string { return &c.Email.From }, checkAddress),
	stringKey("email.smtp.host", "SMTP server", func(c *Config) *string { return &c.Email.SMTP.Host }, nil),
	intKey("email.smtp.port", "SMTP port (465 is implicit TLS, others STARTTLS)", func(c *Config) *int { return &c.Email.SMTP.Port }, 1, maxPort),
	stringKey("email.smtp.username", "SMTP login", func(c *Config) *string { return &c.Email.SMTP.Username }, nil),
	boolPtrKey("email.smtp.use_tls", "Encrypt the SMTP connection (false only for a local relay without a login)", func(c *Config) **bool { return &c.Email.SMTP.UseTLS }, func(c *Config) bool { return c.Email.SMTP.TLS() }),

	inboxEnabledKey(),
	stringKey("inbox.provider", "Mail provider preset that fills the server and port", func(c *Config) *string { return &c.Inbox.Provider }, func(v string) error {
		if _, ok := ProviderByID(v); !ok {
			return fmt.Errorf("unknown provider %q", v)
		}
		return nil
	}),
	stringKey("inbox.server", "IMAP server", func(c *Config) *string { return &c.Inbox.Server }, nil),
	intKey("inbox.port", "IMAP port (993 is implicit TLS, others STARTTLS)", func(c *Config) *int { return &c.Inbox.Port }, 1, maxPort),
	stringKey("inbox.email", "Mailbox login", func(c *Config) *string { return &c.Inbox.Email }, nil),
	stringKey("inbox.folder", "Mailbox folder scanned for replies; empty means INBOX", func(c *Config) *string { return &c.Inbox.Folder }, checkFolder),
	boolKey("inbox.auto_archive", "Move processed replies to the archive folder", func(c *Config) *bool { return &c.Inbox.AutoArchive }),
	stringKey("inbox.archive_folder", "Folder processed replies move to; empty means Outis", func(c *Config) *string { return &c.Inbox.ArchiveFolder }, checkFolder),
	stringKey("inbox.auth_server_id", "Name your mail server puts in Authentication-Results, if replies are never treated as verified; empty for the usual providers", func(c *Config) *string { return &c.Inbox.AuthServerID }, checkFolder),
	enumKey("inbox.account_replies", "What a scan does with replies to account deletion emails: "+strings.Join(accountRepliesModes, ", ")+"; empty is folder", func(c *Config) *string { return &c.Inbox.AccountReplies }, true, accountRepliesModes, nil),

	boolPtrKey("social.enabled", "Show the account deletion checklist (the Accounts tab)", func(c *Config) **bool { return &c.Social.Enabled }, func(c *Config) bool { return c.Social.On() }),
	listKey("social.categories", "Checklist categories shown by default ("+strings.Join(social.Categories, ", ")+"); empty means all", func(c *Config) *[]string { return &c.Social.Categories }, true,
		func(v string) error {
			if !slices.Contains(social.Categories, v) {
				return fmt.Errorf("unknown category %q (use %s)", v, strings.Join(social.Categories, ", "))
			}
			return nil
		}),
	boolKey("social.email", "Allow account deletion emails from the checklist (sent only when you click Send)", func(c *Config) *bool { return &c.Social.Email }),

	fingerprintKey("options.form_reply_approved", "Fingerprint of the approved reply to companies that send you to a web form; empty and it is never sent", func(c *Config) *string { return &c.Options.FormReplyApproved }),
	aiRepliesOnKey(),
	listKey("ai_replies.letters", "Fingerprints of the approved letters that Outis may send by itself", func(c *Config) *[]string { return &c.AIReplies.Letters }, true, checkFingerprint),
	listKey("ai_replies.allow", "Details a company that asks may be given ("+strings.Join(AIReplyDetails, ", ")+")", func(c *Config) *[]string { return &c.AIReplies.Allow }, true,
		func(v string) error {
			if !slices.Contains(AIReplyDetails, v) {
				return fmt.Errorf("unknown detail %q (use %s)", v, strings.Join(AIReplyDetails, ", "))
			}
			return nil
		}),
	aiMonthlyLimitKey(),
	boolKey("ai_replies.no_daily_email", "Turn off the daily email to yourself about replies that need you", func(c *Config) *bool { return &c.AIReplies.NoDailyEmail }),
}

// AIReplyDetails are the values ai_replies.allow takes; a test keeps them equal
// to aireply.Choices, which config can't import.
var AIReplyDetails = []string{"other_emails", "phone", "street_address", "previous_addresses"}

// The most a Key takes. A file that already holds more still loads.
const (
	maxRateLimitMs     = 60 * 60 * 1000 // an hour between emails; much more overflows time.Duration
	maxDailyLimit      = 10000          // more than any usual mail provider allows in a day
	maxResendAfterDays = 3650           // ten years; much more overflows time.Duration
	maxPort            = 65535
	maxAIMonthlyLimit  = 1000 // US dollars, as on the Settings page
)

var accountRepliesModes = []string{AccountRepliesFolder, AccountRepliesLabel, AccountRepliesRead, AccountRepliesLeave}

// exemptKeys are config.yaml settings that are not in Keys: they carry
// secrets or have a flow of their own (profiles, passphrase).
// The parity test fails on any yaml key that is in neither list.
var exemptKeys = []string{
	"profiles", "passphrase_protected",
	"options.notices_seen", // which one-off notices were dismissed: state, not a setting
	"schedule.all_brokers", // profiles that approved writing to every broker on the Letters page: an approval, not a setting
	"ai_replies.api_key",
	"ai_replies.daily_to", // where an email about the person's replies goes: typed on the Settings page only
	"email.smtp.password", "email.smtp.auth",
	"inbox.password", "inbox.auth",
}

// ExemptKeys lists the yaml keys `config` deliberately does not handle.
func ExemptKeys() []string { return slices.Clone(exemptKeys) }

// LookupKey finds a registry key by its dotted name.
func LookupKey(name string) (Key, bool) {
	for _, k := range Keys {
		if k.Name == name {
			return k, true
		}
	}
	return Key{}, false
}

func checkAddress(v string) error {
	if _, err := mail.ParseAddress(v); err != nil {
		return fmt.Errorf("%q is not an email address", v)
	}
	return nil
}

func checkFolder(v string) error {
	if strings.ContainsAny(v, "\r\n\x00") {
		return fmt.Errorf("a folder name can't contain line breaks")
	}
	return nil
}

func stringKey(name, help string, p func(*Config) *string, check func(string) error) Key {
	return Key{Name: name, Type: KeyString, Help: help,
		Get: func(c *Config) string { return *p(c) },
		Set: func(c *Config, v string) error {
			v = strings.TrimSpace(v)
			if check != nil && v != "" {
				if err := check(v); err != nil {
					return err
				}
			}
			*p(c) = v
			return nil
		}}
}

// textKey is a string that keeps its inner whitespace (a template body).
func textKey(name, help string, p func(*Config) *string) Key {
	k := stringKey(name, help, p, nil)
	k.Set = func(c *Config, v string) error {
		*p(c) = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		return nil
	}
	return k
}

// enumKey is a string limited to values; blankOK also allows "" (the default).
// after, if set, runs on the new value before it is stored.
func enumKey(name, help string, p func(*Config) *string, blankOK bool, values []string, after func(*Config, string) error) Key {
	return Key{Name: name, Type: KeyString, Help: help,
		Get: func(c *Config) string { return *p(c) },
		Set: func(c *Config, v string) error {
			v = strings.ToLower(strings.TrimSpace(v))
			if (!blankOK || v != "") && !slices.Contains(values, v) {
				return fmt.Errorf("%q is not one of %s", v, strings.Join(values, ", "))
			}
			if after != nil {
				if err := after(c, v); err != nil {
					return err
				}
			}
			*p(c) = v
			return nil
		}}
}

func intKey(name, help string, p func(*Config) *int, min, max int) Key {
	return Key{Name: name, Type: KeyInt, Help: help,
		Get: func(c *Config) string { return strconv.Itoa(*p(c)) },
		Set: func(c *Config, v string) error {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < min || n > max {
				return fmt.Errorf("%q is not a whole number from %d to %d", v, min, max)
			}
			*p(c) = n
			return nil
		}}
}

// scheduleIntervalKey is the hours between automatic cycles: one that fits
// evenly into a day, so the OS job's slots repeat at the same times.
func scheduleIntervalKey() Key {
	help := "Hours between automatic cycles (" + strings.Trim(strings.Join(strings.Fields(fmt.Sprint(IntervalChoices)), ", "), "[]") + "); 0 means the default of 6. An installed OS schedule keeps its old times until it is set up again in Settings"
	return Key{Name: "schedule.interval_hours", Type: KeyInt, Help: help,
		Get: func(c *Config) string { return strconv.Itoa(c.Schedule.IntervalHours) },
		Set: func(c *Config, v string) error {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || (n != 0 && !slices.Contains(IntervalChoices, n)) {
				return fmt.Errorf("%q is not one of %v (or 0 for the default)", v, IntervalChoices)
			}
			c.Schedule.IntervalHours = n
			return nil
		}}
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0":
		return false, nil
	}
	return false, fmt.Errorf("%q is not true or false", v)
}

func boolKey(name, help string, p func(*Config) *bool) Key {
	return Key{Name: name, Type: KeyBool, Help: help,
		Get: func(c *Config) string { return strconv.FormatBool(*p(c)) },
		Set: func(c *Config, v string) error {
			b, err := parseBool(v)
			if err != nil {
				return err
			}
			*p(c) = b
			return nil
		}}
}

// boolPtrKey is for settings stored as *bool so an explicit false survives
// loading; get gives the effective value when it is unset.
func boolPtrKey(name, help string, p func(*Config) **bool, get func(*Config) bool) Key {
	return Key{Name: name, Type: KeyBool, Help: help,
		Get: func(c *Config) string { return strconv.FormatBool(get(c)) },
		Set: func(c *Config, v string) error {
			b, err := parseBool(v)
			if err != nil {
				return err
			}
			*p(c) = &b
			return nil
		}}
}

func listKey(name, help string, p func(*Config) *[]string, lower bool, check func(string) error) Key {
	return Key{Name: name, Type: KeyList, Help: help,
		Get: func(c *Config) string { return strings.Join(*p(c), ",") },
		Set: func(c *Config, v string) error {
			var out []string
			for _, s := range strings.Split(v, ",") {
				if s = strings.TrimSpace(s); s == "" {
					continue
				}
				if lower {
					s = strings.ToLower(s)
				}
				if check != nil {
					if err := check(s); err != nil {
						return err
					}
				}
				out = append(out, s)
			}
			*p(c) = out
			return nil
		}}
}

// inboxEnabledKey refuses to switch monitoring on before there is a mailbox to
// watch; the password is set through the Settings page or `init`.
func inboxEnabledKey() Key {
	k := boolKey("inbox.enabled", "Watch the inbox for broker replies (needs inbox.email and a server or provider)", func(c *Config) *bool { return &c.Inbox.Enabled })
	set := k.Set
	k.Set = func(c *Config, v string) error {
		if b, err := parseBool(v); err == nil && b && (c.Inbox.Email == "" || (c.Inbox.Server == "" && c.Inbox.Provider == "")) {
			return fmt.Errorf("set inbox.email and inbox.server (or inbox.provider) first")
		}
		return set(c, v)
	}
	return k
}

// aiRepliesOnKey refuses to turn AI replies on before the person has saved
// their own key on the Settings page.
func aiRepliesOnKey() Key {
	k := boolKey("ai_replies.on", "Let Claude read companies' replies, with your own API key", func(c *Config) *bool { return &c.AIReplies.On })
	set := k.Set
	k.Set = func(c *Config, v string) error {
		if b, err := parseBool(v); err == nil && b && c.AIReplies.APIKey == "" {
			return fmt.Errorf("save your Claude API key in Settings first")
		}
		return set(c, v)
	}
	return k
}

func aiMonthlyLimitKey() Key {
	return Key{Name: "ai_replies.monthly_limit", Type: KeyNumber,
		Help: fmt.Sprintf("Most to spend on AI replies in a calendar month, in US dollars (1 to %d); 0 means the default of %d", maxAIMonthlyLimit, DefaultAIMonthlyLimit),
		Get:  func(c *Config) string { return strconv.FormatFloat(c.AIReplies.MonthlyLimit, 'f', -1, 64) },
		Set: func(c *Config, v string) error {
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || n != 0 && !(n >= 1 && n <= maxAIMonthlyLimit) { // also refuses NaN
				return fmt.Errorf("%q is not an amount from 1 to %d (or 0 for the default)", v, maxAIMonthlyLimit)
			}
			c.AIReplies.MonthlyLimit = n
			return nil
		}}
}

// fingerprintKey stores lower case, the way the app writes and compares them.
func fingerprintKey(name, help string, p func(*Config) *string) Key {
	k := stringKey(name, help, p, checkFingerprint)
	set := k.Set
	k.Set = func(c *Config, v string) error { return set(c, strings.ToLower(v)) }
	return k
}

// checkFingerprint accepts the SHA-256 of a wording, which is how an approval
// names the text the person read.
func checkFingerprint(v string) error {
	if b, err := hex.DecodeString(v); err != nil || len(b) != sha256.Size {
		return fmt.Errorf("%q is not the fingerprint of a letter", v)
	}
	return nil
}

// englishCopyKey is options.english_copy. Blank or "none" turns it off.
func englishCopyKey() Key {
	return Key{Name: "options.english_copy", Type: KeyList,
		Help: "Letter kinds that also carry the English text after a translated letter (" + strings.Join(EnglishCopyKinds, ", ") + "); off by default, empty or none turns it off",
		Get: func(c *Config) string {
			var out []string
			for _, k := range EnglishCopyKinds {
				if c.Options.EnglishCopyFor(k) {
					out = append(out, k)
				}
			}
			return strings.Join(out, ",")
		},
		Set: func(c *Config, v string) error {
			var out []string
			for _, s := range strings.Split(strings.ToLower(v), ",") {
				s = strings.TrimSpace(s)
				if s == "" || s == "none" {
					continue
				}
				if err := checkEnglishKind(s); err != nil {
					return err
				}
				if !slices.Contains(out, s) {
					out = append(out, s)
				}
			}
			c.Options.EnglishCopy = out
			return nil
		}}
}

func checkEnglishKind(k string) error {
	if !slices.Contains(EnglishCopyKinds, k) {
		return fmt.Errorf("unknown kind %q (use %s)", k, strings.Join(EnglishCopyKinds, ", "))
	}
	return nil
}

func (o Options) CheckEnglishCopy() error {
	for _, k := range o.EnglishCopy {
		if err := checkEnglishKind(k); err != nil {
			return fmt.Errorf("options.english_copy: %w", err)
		}
	}
	return nil
}
