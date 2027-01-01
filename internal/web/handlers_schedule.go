// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
)

// automationView is what the Settings "Automation" card shows.
type automationView struct {
	Supported bool // OS scheduler available on this platform
	Installed bool // OS job set up
	Legacy    bool // a pre-3.0 OS job is still installed (schedule/legacy.go)
	Enabled   bool // in-app scheduler turned on (schedule.enabled)
	Running   bool // a cycle holds the lock right now
	Every     string
	Hours     int // hours between cycles (schedule.interval_hours)
	Choices   []intervalChoice
	Last      *schedule.State
	LastVia   string
	Next      time.Time // zero when nothing is scheduled
	Message   string
	Success   bool
	Gated     bool // it sends, and a profile has not confirmed its first send yet
	NoHistory bool // it sends, and the history can't be read
	Sends     bool // cycles also email the broker list (schedule.send_requests)
	Approved  bool // cycles write to the brokers for who approved it on the Letters page
	NoInbox   bool // cycles only read the mailbox, and there is none
	Due       int  // companies a sending cycle would email now, over all profiles
	Limit     int  // most emails a day
}

type intervalChoice struct {
	Hours    int
	Label    string // "every 6 hours"
	Selected bool
}

func (s *Server) automationView() automationView {
	v := automationView{
		Supported: schedule.Supported(),
		Installed: s.osInstalled(),
		Legacy:    schedule.LegacyInstalled(),
		Running:   s.cycleInProgress(),
	}
	if cfg := s.getConfig(); cfg != nil {
		v.Enabled = cfg.Schedule.Enabled
		v.Hours = cfg.Schedule.IntervalHours
		v.Sends = cfg.Schedule.SendRequests
		refusal := gateRefusal(sendGateScheduleBlock, s.gateFor(cfg).CycleGated)
		v.Gated, v.NoHistory = refusal == sendGateScheduleBlock, refusal == historyUnreadable
		v.Approved = !v.Sends && cfg.Schedule.Sends()
		v.NoInbox = !cfg.Schedule.Sends() && len(cfg.ConfiguredInboxes()) == 0
		v.Limit = cfg.AutoDailyLimit()
		for _, p := range cfg.GetProfiles() {
			for _, b := range s.listBrokers(p.ID, brokerQuery{Status: "eligible"}) {
				if strings.TrimSpace(b.Email) != "" {
					v.Due++
				}
			}
		}
	}
	v.Every, v.Hours = schedule.EveryFor(v.Hours), config.Schedule{IntervalHours: v.Hours}.Hours()
	for _, h := range config.IntervalChoices {
		v.Choices = append(v.Choices, intervalChoice{Hours: h, Label: schedule.EveryFor(h), Selected: h == v.Hours})
	}
	if st, err := schedule.LoadState(s.dataDir); err == nil && st != nil {
		v.Last = st
		v.LastVia = map[string]string{"os": "OS scheduler", "serve": "this web app", "once": "outis auto --once", "loop": "outis auto"}[st.Mode]
		if v.Enabled && !v.Installed {
			v.Next = st.LastRun.Add(schedule.IntervalFor(v.Hours))
		}
	}
	if v.Installed {
		v.Next = schedule.NextOSRunEvery(time.Now(), v.Hours)
	}
	return v
}

// handleSettingsAutomation handles the Automation card's buttons. These act
// on every profile: a cycle sends for all of them.
func (s *Server) handleSettingsAutomation(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		s.renderAutomationMessage(w, r, "Failed to parse form", false)
		return
	}

	act := s.act()
	p, action := s.activeProfile(r), r.FormValue("action")
	hours, done := 0, ""
	var err error
	switch action {
	case "interval":
		if act.Cfg == nil {
			s.renderAutomationMessage(w, r, "Finish setup before changing the interval.", false)
			return
		}
		hours, err = strconv.Atoi(r.FormValue("interval_hours"))
		if err != nil || !slices.Contains(config.IntervalChoices, hours) {
			s.renderAutomationMessage(w, r, "Pick one of the listed intervals.", false)
			return
		}
		limit := 0
		if r.Form.Has("daily_limit") {
			if limit, err = strconv.Atoi(strings.TrimSpace(r.FormValue("daily_limit"))); err != nil || limit < 1 {
				s.renderAutomationMessage(w, r, "Most emails a day must be a positive number.", false)
				return
			}
		}
		task := r.FormValue("automation_task")
		err = act.UpdateStarting(func(c *config.Config) error { // only its own fields, over whatever was saved since
			c.Schedule.IntervalHours = hours
			if task != "" {
				c.Schedule.SendRequests = task == "send"
			}
			if limit == 0 {
				return nil
			}
			// what the form showed is in effect already, even above the maximum
			if err := actions.CheckSetting("schedule.daily_limit", strconv.Itoa(limit)); err != nil && limit != c.AutoDailyLimit() {
				return actions.Refusal{Kind: actions.Invalid, Text: "Most emails a day: " + err.Error()}
			}
			c.Schedule.DailyLimit = limit
			return nil
		})
		done = "Outis now runs " + schedule.EveryFor(hours) + "."
		if s.osInstalled() {
			done += " The scheduled job keeps its old times until you remove it and schedule it again."
		}
	default:
		err = act.Automation(p, action, 0)
		if err == nil && act.Cfg != nil {
			hours = act.Cfg.Schedule.IntervalHours
		}
		done = map[string]string{
			"enable":  "Automation is on. Outis runs " + schedule.EveryFor(hours) + " while this web app is open.",
			"disable": "In-app automation is off.",
			"install": "Scheduled. Your OS now runs Outis " + schedule.EveryFor(hours) + ", even when this web app is closed.",
			"remove":  "Removed the scheduled job.",
			"run":     "Started a run. Refresh in a minute to see the result.",
		}[action]
	}
	if err != nil {
		s.renderAutomationMessage(w, r, saveProblem(err), false)
		return
	}
	s.renderAutomationMessage(w, r, done, true)
}

func (s *Server) renderAutomationMessage(w http.ResponseWriter, r *http.Request, message string, success bool) {
	v := s.automationView()
	v.Message, v.Success = message, success
	s.renderSettings(w, r, map[string]interface{}{"Automation": v})
}
