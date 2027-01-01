// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"log"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
)

// act is what the shared steps in internal/actions work with, from the state
// the server has now. Build it again for each step; don't keep one.
func (s *Server) act() *actions.Env {
	e := &actions.Env{
		Cfg: s.getConfig(), ConfigPath: s.configPath, DataDir: s.dataDir, BrokerOverride: s.BrokerOverride,
		Store: s.historyStore, Engine: s.tmplEngine, Brokers: s.brokers(), By: "web",
		Busy: func(profileID string) bool {
			s.cycleMu.Lock()
			defer s.cycleMu.Unlock()
			return s.sendingLocked(profileID)
		},
		OS: actions.OSSchedule{Installed: s.osInstalled, Install: s.installOS, Remove: s.removeOS},
	}
	// Not under lockConfig: Update takes that lock itself.
	e.Update = func(change func(*config.Config) error) error {
		defer s.lockConfig()()
		next := &config.Config{}
		if cfg := s.getConfig(); cfg != nil {
			next = cfg.Clone()
		}
		if err := change(next); err != nil {
			return err
		}
		if err := s.saveConfig(next); err != nil {
			return err
		}
		s.useConfig(next)
		e.Cfg = next
		return nil
	}
	return e
}

// sendingLocked reports a cycle of this server, or a send job of the profile.
// The caller holds cycleMu.
func (s *Server) sendingLocked(profileID string) bool {
	return s.cycleRunning || s.jobManager.GetActive(profileID) != nil
}

// read runs get, and when that fails again without the history: the pages then
// show every broker as never written to rather than nothing at all.
func (s *Server) read(get func(*actions.Env) error) error {
	e := s.act()
	err := get(e)
	if err == nil || e.Store == nil {
		return err
	}
	log.Printf("Error: showing brokers without their history: %v", err)
	e.Store = nil
	return get(e)
}
