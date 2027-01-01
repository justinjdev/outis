// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/release"
)

const releaseNotice = "release-" // before the version, in options.notices_seen

// updateNotice says that a newer Outis is out.
type updateNotice struct {
	ID, Version, Current, Page string
	Server                     bool   // installed by scripts/install.sh, so the line may be for it
	Line                       string // for the shell of the Proxmox server
}

// updateFor is the newer release the last check found, nil for none or when the
// person doesn't want to know.
func (s *Server) updateFor(cfg *config.Config) *updateNotice {
	if cfg == nil || cfg.Options.NoUpdateCheck {
		return nil
	}
	v := release.Waiting(s.dataDir, Version)
	if v == "" {
		return nil
	}
	return &updateNotice{ID: releaseNotice + v, Version: v, Current: Version, Page: release.Page(v), Server: s.claudeHost().installed, Line: release.ProxmoxLine}
}

// updateBanner is updateFor until the person puts that version aside. Settings
// goes on showing it.
func (s *Server) updateBanner(cfg *config.Config) *updateNotice {
	n := s.updateFor(cfg)
	if n == nil || slices.Contains(cfg.Options.NoticesSeen, n.ID) {
		return nil
	}
	return n
}

// updatesCard is the "New versions" card in Settings.
type updatesCard struct {
	On, Development bool
	Current         string
	CheckedOn       string // empty before the first check
	New             *updateNotice
}

func (s *Server) updatesCard(cfg *config.Config) updatesCard {
	c := updatesCard{On: cfg != nil && !cfg.Options.NoUpdateCheck, Development: !release.IsRelease(Version), Current: Version, New: s.updateFor(cfg)}
	if st := release.Load(s.dataDir); !st.CheckedAt.IsZero() {
		c.CheckedOn = st.CheckedAt.Local().Format("January 2, 2006")
	}
	return c
}

func (s *Server) handleSettingsUpdates(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Failed to parse form", http.StatusBadRequest)
		return
	}
	off := r.PostFormValue("update_check") == ""
	if err := s.act().Update(func(c *config.Config) error { c.Options.NoUpdateCheck = off; return nil }); err != nil {
		s.renderSettings(w, r, map[string]any{"UpdatesMessage": saveProblem(err), "UpdatesSuccess": false})
		return
	}
	msg := "Saved. Outis looks once a day."
	if off {
		msg = "Saved. Outis no longer looks for new versions."
	}
	s.renderSettings(w, r, map[string]any{"UpdatesMessage": msg, "UpdatesSuccess": true})
}

// isReleaseNotice reports whether id is one that updateBanner gives out.
func isReleaseNotice(id string) bool {
	v, ok := strings.CutPrefix(id, releaseNotice)
	return ok && release.IsRelease(v)
}

// runUpdateChecks looks for a newer release once a day until ctx ends. A
// development build has no version to compare, and before setup nobody was told.
func (s *Server) runUpdateChecks(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		s.checkForUpdate(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) checkForUpdate(ctx context.Context, now time.Time) {
	cfg := s.getConfig()
	if cfg == nil || cfg.Options.NoUpdateCheck || !release.IsRelease(Version) || !release.Load(s.dataDir).Due(now) {
		return
	}
	if err := release.Check(ctx, s.releaseURL, s.dataDir, now); err != nil && ctx.Err() == nil {
		log.Printf("Could not look for a newer Outis, trying again tomorrow: %v", err)
	}
}
