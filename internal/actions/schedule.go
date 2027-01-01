// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"log"
	"strconv"

	"github.com/justinjdev/outis/internal/config"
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

// replaced in tests, which run from a temporary program and on any OS
var newJob, schedulerSupported = schedule.NewJob, schedule.Supported

func (e *Env) osJob() (schedule.Job, error) {
	if e.Cfg == nil {
		return schedule.Job{}, Refusal{Blocked, "Finish setup before scheduling."}
	}
	if !schedulerSupported() {
		return schedule.Job{}, Refusal{Blocked, "Your OS has no supported scheduler. Use the in-app option instead."}
	}
	job, err := newJob(e.Cfg, e.ConfigPath)
	if err != nil {
		return job, notInstalled(err)
	}
	return job, nil
}

func notInstalled(err error) Refusal {
	return Refusal{Blocked, "Couldn't install the scheduled job: " + err.Error()}
}

// startBlocked refuses a change that lets automatic runs send before the
// person has confirmed what sending does.
func (e *Env) startBlocked(before, after *config.Config) error {
	next := *e
	next.Cfg = after
	if after.Schedule.SendRequests && !before.Schedule.SendRequests {
		return gateBlocked(next.AnySendGated)
	}
	if after.Schedule.Enabled && !before.Schedule.Enabled {
		return gateBlocked(next.CycleGated)
	}
	return nil
}

func gateBlocked(gated func() (bool, error)) error {
	yes, err := gated()
	if err != nil {
		log.Printf("Error: not sending, because the history can't be read: %v", err)
		return Refusal{Blocked, "Outis can’t read its history, so it won’t send anything."}
	}
	if yes {
		return Refusal{Blocked, "Confirm “Before your first send” on the Brokers page before turning on automation."}
	}
	return nil
}
