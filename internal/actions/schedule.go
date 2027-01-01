// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"log"
	"slices"
	"strconv"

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
		if err := gateBlocked(e.CycleGated); err != nil {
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
	if err := gateBlocked(e.CycleGated); err != nil {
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
	next := *e
	next.Cfg = after
	starts := after.Schedule.Enabled && !before.Schedule.Enabled ||
		after.Schedule.SendRequests && !before.Schedule.SendRequests ||
		runsMaySend(after) && !runsMaySend(before)
	err := gateBlocked(func() (bool, error) {
		return next.gatedAmong(func(id string) bool {
			return after.Schedule.SendsFor(id) && (starts || !before.Schedule.SendsFor(id))
		})
	})
	if r, ok := errors.AsType[Refusal](err); ok && r.Text == confirmFirst && before.IsManualSend() {
		return Refusal{Blocked, "Automatic runs would write to companies before you confirmed “Before your first send”. Turn off their letters first, then confirm it on the Brokers page."} // which has no such card while sending by hand
	}
	return err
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
	AIReads    bool // gives them to Claude
	AILetters  bool // sends the approved letters about them
	FormReply  bool // sends the approved reply about web forms
	DailyEmail bool // tells the person what waits for them
}

// WorkOf leaves out whether a mail account is connected: that is done on its
// page, and nobody is asked again then.
func WorkOf(c *config.Config) CycleWork {
	sends, mailbox := runsMaySend(c), len(c.ConfiguredInboxes()) > 0
	ai := mailbox && c.AIReplies.Active()
	return CycleWork{
		Requests:   sends && slices.ContainsFunc(c.GetProfiles(), func(p config.NamedProfile) bool { return c.Schedule.SendsFor(p.ID) }),
		Mailbox:    mailbox,
		AIReads:    ai,
		AILetters:  ai && sends && approvedLetters(c),
		FormReply:  mailbox && sends && formreply.Approved(c),
		DailyEmail: ai && sends && !c.AIReplies.NoDailyEmail,
	}
}

// Adds reports whether a run does something under w that it didn't under before.
func (w CycleWork) Adds(before CycleWork) bool {
	return w.Requests && !before.Requests || w.Mailbox && !before.Mailbox || w.AIReads && !before.AIReads ||
		w.AILetters && !before.AILetters || w.FormReply && !before.FormReply || w.DailyEmail && !before.DailyEmail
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

const confirmFirst = "Confirm “Before your first send” on the Brokers page before turning on automation."

func gateBlocked(gated func() (bool, error)) error {
	yes, err := gated()
	if err != nil {
		log.Printf("Error: not sending, because the history can't be read: %v", err)
		return Refusal{Blocked, "Outis can’t read its history, so it won’t send anything."}
	}
	if yes {
		return Refusal{Blocked, confirmFirst}
	}
	return nil
}
