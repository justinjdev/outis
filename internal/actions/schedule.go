// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/schedule"
)

// Automation does what a button on the Automation card does. It acts for every
// profile, since a cycle sends for all of them; p is the one in use.
//
//	enable, disable  cycles while the web app is open
//	interval         hours between cycles, one of config.IntervalChoices
//	install, remove  cycles by the computer's own scheduler, with Outis closed
//	run              one cycle now
func (e *Env) Automation(p config.NamedProfile, action string, hours int) error {
	switch action {
	case "enable", "install", "run":
		if err := e.cycleBlocked(); err != nil {
			return err
		}
	}
	unset := e.Cfg == nil
	switch action {
	case "enable", "disable":
		if unset {
			return Refusal{Blocked, "Finish setup before turning on automation."}
		}
		return e.ChangeSettings([]Setting{{"schedule.enabled", strconv.FormatBool(action == "enable")}})
	case "interval":
		if unset {
			return Refusal{Blocked, "Finish setup before changing the interval."}
		}
		return e.ChangeSettings([]Setting{{"schedule.interval_hours", strconv.Itoa(hours)}})
	case "install":
		job, err := e.osJob()
		if err != nil {
			return err
		}
		if err := e.OS.Install(job); err != nil {
			return notInstalled(err)
		}
		return nil
	case "remove":
		if err := e.OS.Remove(); err != nil {
			return Refusal{Blocked, "Couldn't remove the scheduled job: " + err.Error()}
		}
		return nil
	case "run":
		if unset {
			return Refusal{Blocked, "Finish setup first."}
		}
		if e.Busy != nil && e.Busy(p.ID) {
			return Refusal{Busy, "Something is already sending. Try again once it finishes."}
		}
		return e.RunNow()
	}
	return Refusal{Invalid, "Unknown action"}
}

// AutomationRule says what an Automation action takes: starting runs is like
// turning on schedule.enabled, stopping them like turning it off.
func AutomationRule(action string) config.Rule {
	off, on := &config.Config{}, &config.Config{Schedule: config.Schedule{Enabled: true}}
	if action == "disable" || action == "remove" {
		return config.RuleFor("schedule.enabled", on, off)
	}
	return config.RuleFor("schedule.enabled", off, on)
}

// CanSchedule says why "install" would be refused, without doing it.
func (e *Env) CanSchedule() error {
	if err := e.cycleBlocked(); err != nil {
		return err
	}
	_, err := e.osJob()
	return err
}

// NewJob and SchedulerSupported are replaced in tests, which run from a
// temporary program and on any OS.
var NewJob, SchedulerSupported = schedule.NewJob, schedule.Supported

func (e *Env) osJob() (schedule.Job, error) {
	if e.Cfg == nil {
		return schedule.Job{}, Refusal{Blocked, "Finish setup before scheduling."}
	}
	if !SchedulerSupported() {
		return schedule.Job{}, Refusal{Blocked, "Your OS has no supported scheduler. Use the in-app option instead."}
	}
	job, err := NewJob(e.Cfg, e.ConfigPath)
	if err != nil {
		return job, notInstalled(err)
	}
	return job, nil
}

func notInstalled(err error) Refusal {
	return Refusal{Blocked, "Couldn't install the scheduled job: " + err.Error()}
}

// StartBlocked is the one check for a change after which automatic runs would
// send for someone who has not confirmed what sending does, whichever of the
// settings involved comes last. A change that starts nothing passes, so things
// can always be turned off.
func (e *Env) StartBlocked(before, after *config.Config) error {
	switchedOn := after.Schedule.Enabled && !before.Schedule.Enabled || after.Schedule.SendRequests && !before.Schedule.SendRequests
	starts := switchedOn || runsMaySend(after) && !runsMaySend(before)
	next := *e
	next.Cfg = after
	who, err := next.unconfirmed(func(id string) bool {
		return after.Schedule.SendsFor(id) && (starts || !before.Schedule.SendsFor(id))
	})
	switch {
	case err != nil || who == nil:
		return err
	case before.IsManualSend(): // the Brokers page has no such card then
		var where []string
		if after.Schedule.SendRequests {
			where = append(where, "choose “Check my mailbox only” under Automation in Settings")
		}
		if len(after.Schedule.AllBrokers) > 0 {
			where = append(where, "stop them on the Letters page")
		}
		return Refusal{Blocked, fmt.Sprintf("Automatic runs would write to companies%s before “Before your first send” is confirmed. First turn their letters off: %s. Then let Outis send by itself, and confirm it on the Brokers page.", next.forWhom(who), strings.Join(where, " and "))}
	case switchedOn:
		return next.confirmFirst(who, "turning on automation")
	}
	return next.confirmFirst(who, "automatic runs can send")
}

// UpdateStarting is Update for a change that can start automatic letters.
func (e *Env) UpdateStarting(change func(*config.Config) error) error {
	return e.Update(func(c *config.Config) error {
		before := c.Clone()
		if err := change(c); err != nil {
			return err
		}
		return e.StartBlocked(before, c)
	})
}

// runsMaySend reports whether Outis sends anything by itself under c.
func runsMaySend(c *config.Config) bool { return !c.IsManualSend() && !c.Options.DryRun }

// CycleWork is everything one automatic run does under a config. It follows
// autoCycle in cmd/outis.
type CycleWork struct {
	Requests   bool // writes to companies that are due
	Mailbox    bool // looks for answers
	Moves      bool // moves the ones it handled to another folder
	AIReads    bool // gives them to Claude
	AILetters  bool // sends the approved letters about them
	FormReply  bool // sends the approved reply about web forms
	DailyEmail bool // tells the person what waits for them
}

// WorkOf says what runs do once a mail account is connected, since nobody is
// asked again then. WithoutAccount says for whom none is yet.
func WorkOf(c *config.Config) CycleWork {
	sends, mailbox := runsMaySend(c), len(c.ConfiguredInboxes()) > 0
	ai := mailbox && c.AIReplies.Active()
	return CycleWork{
		Requests:   sends && slices.ContainsFunc(c.GetProfiles(), func(p config.NamedProfile) bool { return c.Schedule.SendsFor(p.ID) }),
		Mailbox:    mailbox,
		Moves:      slices.ContainsFunc(c.ConfiguredInboxes(), func(in config.InboxConfig) bool { return in.AutoArchive }),
		AIReads:    ai,
		AILetters:  ai && sends && approvedLetters(c),
		FormReply:  mailbox && sends && formreply.Approved(c),
		DailyEmail: ai && sends && !c.AIReplies.NoDailyEmail,
	}
}

// Adds reports whether a run does something under w that it didn't under before.
func (w CycleWork) Adds(before CycleWork) bool {
	return w.Requests && !before.Requests || w.Mailbox && !before.Mailbox || w.Moves && !before.Moves || w.AIReads && !before.AIReads ||
		w.AILetters && !before.AILetters || w.FormReply && !before.FormReply || w.DailyEmail && !before.DailyEmail
}

// WithoutAccount is the profiles that runs under c would send something for, but
// can't, because no mail account is connected.
func WithoutAccount(c *config.Config) []string {
	w := WorkOf(c)
	var ids []string
	for _, p := range c.GetProfiles() {
		requests := w.Requests && c.Schedule.SendsFor(p.ID)
		if (requests || w.AILetters || w.FormReply || w.DailyEmail) && !c.EmailForProfile(p).Configured() {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

func approvedLetters(c *config.Config) bool {
	return slices.ContainsFunc(aireply.Letters, func(l aireply.Letter) bool { return aireply.Approved(c, l.ID) })
}

// SecondLetters says what could let an automatic run write again to a company
// that already answered, by the rules of aireply.Holding: off is what would hold
// that back and isn't on, and elsewhere that someone it writes for isn't asking
// under Texas law, the only one whose letters are held back.
func SecondLetters(c *config.Config) (off []string, elsewhere bool) {
	var mailbox, ai, letter bool
	for _, p := range c.GetProfiles() {
		if !c.Schedule.SendsFor(p.ID) {
			continue
		}
		mailbox = mailbox || !c.InboxForProfile(p).Enabled
		if !p.InTexas() || c.RequestTemplate(p.Profile) != "tdpsa" {
			elsewhere = true
			continue
		}
		ai = ai || !c.AIReplies.Active()
		letter = letter || !aireply.Approved(c, aireply.LetterOverdue)
	}
	if mailbox {
		off = append(off, "the mailbox check")
	}
	if ai {
		off = append(off, "AI replies")
	}
	if letter {
		off = append(off, "the letter about a missed deadline")
	}
	return off, elsewhere
}

// cycleBlocked refuses automatic runs until everyone they write for has
// confirmed.
func (e *Env) cycleBlocked() error {
	if e.Cfg == nil {
		return nil
	}
	who, err := e.unconfirmed(e.Cfg.Schedule.SendsFor)
	if err != nil || who == nil {
		return err
	}
	return e.confirmFirst(who, "turning on automation")
}

// Unconfirmed refuses an automatic run's letters for a profile that is
// SendGated, such as one added after automation was turned on.
func (e *Env) Unconfirmed(profileID string) error {
	who, err := e.unconfirmed(func(id string) bool { return id == profileID })
	if err != nil || who == nil {
		return err
	}
	return e.confirmFirst(who, "automatic runs can send")
}

// unconfirmed is the profiles, among those that count, that are SendGated.
func (e *Env) unconfirmed(counts func(profileID string) bool) (ids []string, err error) {
	for _, p := range e.Cfg.GetProfiles() {
		if !counts(p.ID) {
			continue
		}
		gated, err := e.SendGated(p.ID)
		if err != nil {
			log.Printf("Error: not sending, because the history can't be read: %v", err)
			return nil, Refusal{Blocked, "Outis can’t read its history, so it won’t send anything."}
		}
		if gated {
			ids = append(ids, p.ID)
		}
	}
	return ids, nil
}

func (e *Env) confirmFirst(who []string, before string) Refusal {
	return Refusal{Blocked, fmt.Sprintf("Confirm “Before your first send” on the Brokers page%s before %s.", e.forWhom(who), before)}
}

// forWhom names the profiles where there are several to confuse them with.
func (e *Env) forWhom(ids []string) string {
	switch {
	case len(e.Cfg.GetProfiles()) < 2:
		return ""
	case len(ids) == 1:
		return " for profile “" + ids[0] + "”"
	}
	return " for profiles “" + strings.Join(ids, "”, “") + "”"
}
