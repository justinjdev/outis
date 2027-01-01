// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"fmt"
	"io/fs"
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
		StartRun: func() bool {
			return !s.jobManager.AnyActive() && !s.cycleInProgress() && s.startCycle()
		},
	}
	e.Update = func(change func(*config.Config) error) error {
		if err := s.update(change); err != nil {
			return err
		}
		e.Cfg, e.Brokers = s.getConfig(), s.brokers()
		return nil
	}
	return e
}

// update is Env.Update. Unlike lockConfig, which it must not run under, it
// gives up when it can't get the lock or read the file, so it never writes over
// something it has not seen.
func (s *Server) update(change func(*config.Config) error) error {
	if s.configPath == "" {
		return errors.New("there is no config file to save to")
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	release, err := config.Lock(s.configPath)
	if err != nil {
		return err
	}
	defer release()
	// refreshConfig only logs a broken file
	if _, err := config.Load(s.configPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.refreshConfig()
	was := s.getConfig()
	next, err := actions.Change(was, change)
	if err != nil {
		return actions.AsRefusal(err)
	}
	if s.demo && hasMailAccount(next) {
		return actions.Refusal{Kind: actions.Blocked, Text: demoNoMail}
	}
	list, err := actions.Relist(s.BrokerOverride, was, next)
	if err != nil {
		return err
	}
	if err := s.saveConfig(next); err != nil {
		return actions.AsRefusal(err)
	}
	saved, err := config.Load(s.configPath) // fills the defaults
	if err == nil {
		next = saved
	}
	s.useConfig(next)
	if list != nil {
		s.brokerDB.Store(list)
	}
	if err != nil {
		return fmt.Errorf("saved, but it can't be read back: %w", err)
	}
	return nil
}

// sendingLocked reports a cycle of this server, or a send job of the profile.
// The caller holds cycleMu.
func (s *Server) sendingLocked(profileID string) bool {
	return s.cycleRunning || s.jobManager.GetActive(profileID) != nil
}

// read runs get, and when that fails again without the history: the pages then
// show every broker as never written to rather than nothing at all. For pages
// only: anything that sends must refuse on the error instead.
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
