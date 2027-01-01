// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
)

// fileStamp identifies a config file version cheaply; "" when it can't be read.
func fileStamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d/%d", st.ModTime().UnixNano(), st.Size())
}

// refreshConfig reloads config.yaml when it changed on disk, so edits made
// outside this server (by hand, an automatic run) show up in a running
// `outis serve` without a restart. A file that fails to load keeps the
// current config and is tried again each time. The broker list follows when
// the settings that pick it changed.
func (s *Server) refreshConfig() {
	if s.configPath == "" {
		return
	}
	stamp := fileStamp(s.configPath)
	if stamp == "" {
		return
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	if s.cfgStamp == "" { // configPath was set after NewServer (tests): adopt the file as current
		s.cfgStamp = stamp
		return
	}
	if stamp == s.cfgStamp {
		return
	}
	cfg, err := config.Load(s.configPath)
	if err != nil {
		// Tried again each time, even if the file looks the same once it can be
		// read, but logged once.
		if failed := "failed " + stamp; s.cfgStamp != failed {
			s.cfgStamp = failed
			log.Printf("config reload: %v", err)
		}
		return
	}
	list, err := actions.Relist(s.BrokerOverride, s.getConfig(), cfg)
	if err != nil {
		log.Printf("config reload: keeping the old broker list: %v", err)
	}
	s.useConfig(cfg)
	if list != nil {
		s.brokerDB.Store(list)
	}
	s.cfgStamp = fileStamp(s.configPath) // Load may have migrated and rewritten the file
}

// useConfig makes cfg current for the letters too: the template engine keeps its
// own copy of the options that shape them (minimal_details, english_copy, the
// custom template).
func (s *Server) useConfig(cfg *config.Config) {
	s.config.Store(cfg)
	if err := s.tmplEngine.UseConfig(cfg); err != nil {
		log.Printf("config reload: custom template: %v", err)
	}
}

// saveConfig writes cfg and remembers the resulting file version, so the web
// UI's own saves aren't mistaken for outside edits. It never writes over a file
// that can't be read: what is in it would be lost.
func (s *Server) saveConfig(cfg *config.Config) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	if _, err := config.LoadWithoutPasswords(s.configPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := config.Save(s.configPath, cfg); err != nil {
		return err
	}
	s.cfgStamp = fileStamp(s.configPath)
	return nil
}

// lockConfig starts a config read-modify-write: it holds cfgMu and the
// cross-process config.lock until the returned func runs, and first picks up
// outside edits so a save can't write a stale copy over them. Use as
// `defer s.lockConfig()()` before getConfig.
func (s *Server) lockConfig() func() {
	s.cfgMu.Lock()
	release := func() {}
	if s.configPath != "" {
		r, err := config.Lock(s.configPath)
		if err != nil {
			// shortcut: a holder stuck past the timeout degrades to the in-process
			// lock only; return the error to handlers if this ever shows in logs
			log.Printf("config lock: %v", err)
		} else {
			release = r
		}
	}
	s.refreshConfig()
	return func() {
		release()
		s.cfgMu.Unlock()
	}
}

func (s *Server) reloadConfigOnChange(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.refreshConfig()
		next.ServeHTTP(w, r)
	})
}
