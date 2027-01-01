// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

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

	switch r.FormValue("action") {
	case "enable", "install", "run":
		if msg := gateRefusal(sendGateScheduleBlock, s.gateFor(s.getConfig()).CycleGated); msg != "" {
			s.renderAutomationMessage(w, r, msg, false)
			return
		}
	}

	switch r.FormValue("action") {
	case "enable", "disable":
		defer s.lockConfig()()
		cfg := s.getConfig()
		if cfg == nil {
			s.renderAutomationMessage(w, r, "Finish setup before turning on automation.", false)
			return
		}
		newCfg := *cfg
		newCfg.Schedule.Enabled = r.FormValue("action") == "enable"
		if err := s.saveConfig(&newCfg); err != nil {
			s.renderAutomationMessage(w, r, "Failed to save configuration: "+err.Error(), false)
			return
		}
		s.config.Store(&newCfg)
		if newCfg.Schedule.Enabled {
			s.renderAutomationMessage(w, r, "Automation is on. Outis runs "+schedule.EveryFor(newCfg.Schedule.IntervalHours)+" while this web app is open.", true)
		} else {
			s.renderAutomationMessage(w, r, "In-app automation is off.", true)
		}

	case "interval":
		defer s.lockConfig()()
		cfg := s.getConfig()
		if cfg == nil {
			s.renderAutomationMessage(w, r, "Finish setup before changing the interval.", false)
			return
		}
		hours, err := strconv.Atoi(r.FormValue("interval_hours"))
		if err != nil || !slices.Contains(config.IntervalChoices, hours) {
			s.renderAutomationMessage(w, r, "Pick one of the listed intervals.", false)
			return
		}
		newCfg := *cfg
		newCfg.Schedule.IntervalHours = hours
		if task := r.FormValue("automation_task"); task != "" {
			newCfg.Schedule.SendRequests = task == "send"
		}
		if r.Form.Has("daily_limit") {
			limit, err := strconv.Atoi(strings.TrimSpace(r.FormValue("daily_limit")))
			if err != nil || limit < 1 {
				s.renderAutomationMessage(w, r, "Most emails a day must be a positive number.", false)
				return
			}
			newCfg.Schedule.DailyLimit = limit
		}
		if newCfg.Schedule.SendRequests && !cfg.Schedule.SendRequests {
			if msg := gateRefusal(sendGateScheduleBlock, s.gateFor(cfg).AnySendGated); msg != "" {
				s.renderAutomationMessage(w, r, msg, false)
				return
			}
		}
		if err := s.saveConfig(&newCfg); err != nil {
			s.renderAutomationMessage(w, r, "Failed to save configuration: "+err.Error(), false)
			return
		}
		s.config.Store(&newCfg)
		msg := "Outis now runs " + schedule.EveryFor(hours) + "."
		if s.osInstalled() {
			msg += " The scheduled job keeps its old times until you remove it and schedule it again."
		}
		s.renderAutomationMessage(w, r, msg, true)

	case "install":
		cfg := s.getConfig()
		if cfg == nil {
			s.renderAutomationMessage(w, r, "Finish setup before scheduling.", false)
			return
		}
		if !schedule.Supported() {
			s.renderAutomationMessage(w, r, "Your OS has no supported scheduler. Use the in-app option instead.", false)
			return
		}
		job, err := schedule.NewJob(cfg, s.configPath)
		if err == nil {
			err = s.installOS(job)
		}
		if err != nil {
			s.renderAutomationMessage(w, r, "Couldn't install the scheduled job: "+err.Error(), false)
			return
		}
		s.renderAutomationMessage(w, r, "Scheduled. Your OS now runs Outis "+schedule.EveryFor(cfg.Schedule.IntervalHours)+", even when this web app is closed.", true)

	case "remove":
		if err := s.removeOS(); err != nil {
			s.renderAutomationMessage(w, r, "Couldn't remove the scheduled job: "+err.Error(), false)
			return
		}
		s.renderAutomationMessage(w, r, "Removed the scheduled job.", true)

	case "run":
		if s.getConfig() == nil {
			s.renderAutomationMessage(w, r, "Finish setup first.", false)
			return
		}
		if s.jobManager.AnyActive() || s.cycleInProgress() || !s.startCycle() {
			s.renderAutomationMessage(w, r, "Something is already sending. Try again once it finishes.", false)
			return
		}
		s.renderAutomationMessage(w, r, "Started a run. Refresh in a minute to see the result.", true)

	default:
		s.renderAutomationMessage(w, r, "Unknown action", false)
	}
}

func (s *Server) renderAutomationMessage(w http.ResponseWriter, r *http.Request, message string, success bool) {
	v := s.automationView()
	v.Message, v.Success = message, success
	s.renderSettings(w, r, map[string]interface{}{"Automation": v})
}
