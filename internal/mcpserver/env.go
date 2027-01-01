// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"errors"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
)

// env is what the shared steps work with, read fresh from the files, and the
// profile this server works for. Before setup there is no config: Cfg is nil
// and the profile empty. Build it again for each step; don't keep one.
func (s *Service) env() (*actions.Env, config.NamedProfile, error) {
	var p config.NamedProfile
	e, err := actions.Load(s.opts.ConfigPath, s.opts.BrokerPath, s.store, s.actor())
	if err != nil {
		return nil, p, err
	}
	e.Busy = func(profileID string) bool { return s.jobs.GetActive(profileID) != nil }
	if s.demo != nil { // made-up data must never reach the computer's own scheduler
		no := errors.New("the demo can't change this computer's schedule")
		e.OS = actions.OSSchedule{
			Installed: func() bool { return false },
			Install:   func(schedule.Job) error { return no },
			Remove:    func() error { return no },
		}
	}
	if e.Cfg == nil {
		return e, p, nil
	}
	p, err = e.Cfg.GetProfile(s.opts.ProfileID)
	return e, p, err
}
