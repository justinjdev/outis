// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
	"github.com/justinjdev/outis/internal/template"
)

const (
	sendGateMessage       = "Confirm “Before your first send” on the Brokers page first."
	sendGateScheduleBlock = "Confirm “Before your first send” on the Brokers page before turning on automation."
	historyUnreadable     = actions.HistoryUnreadable
)

func sendGateID(profileID string) string { return actions.SendGateID(profileID) }

// gateFor is act with cfg, which the caller already read.
func (s *Server) gateFor(cfg *config.Config) *actions.Env {
	e := s.act()
	e.Cfg = cfg
	return e
}

// gateRefusal is why nothing may be sent yet, or empty: confirm, or that the
// history can't tell whether there is anything to confirm.
func gateRefusal(confirm string, gated func() (bool, error)) string {
	yes, err := gated()
	switch {
	case err != nil:
		log.Printf("Error: not sending, because the history can't be read: %v", err)
		return historyUnreadable
	case yes:
		return confirm
	}
	return ""
}

func (s *Server) sendRefusal(cfg *config.Config, profileID string) string {
	if p, err := cfg.GetProfile(profileID); err == nil && cfg.NeedsCountry(p.Profile) {
		return "Nothing was sent. " + actions.CountryMissing
	}
	return gateRefusal(sendGateMessage, func() (bool, error) { return s.gateFor(cfg).SendGated(profileID) })
}

// sendGate is what the card on the Brokers page shows.
type sendGate struct {
	Fields            []string
	Total, DailyLimit int
	Region            int  // companies with only European and worldwide brokers
	Now               int  // companies the current settings reach
	EUPicked          bool // the settings already say European and worldwide only
	Choices           bool // the options are shared by all profiles, so only a single profile picks them here
	AskScope          bool
	// The verified list, offered as a smaller first send; zero hides the offer.
	Verified, VerifiedRegion int
	verified                 *broker.BrokerDatabase
	Minimal                  bool
}

func (s *Server) sendGateFor(cfg *config.Config, p config.NamedProfile) *sendGate {
	// No card when the history can't be read: confirming it would let sends through.
	if gated, err := s.gateFor(cfg).SendGated(p.ID); !gated || err != nil {
		return nil
	}
	eu := broker.Set([]string{"eu"})
	g := &sendGate{
		DailyLimit: effectiveDailyLimit(cfg),
		Choices:    len(cfg.GetProfiles()) == 1,
		Minimal:    cfg.Options.MinimalDetails,
		EUPicked:   broker.EUOnly(cfg.Options.Regions),
	}
	var letters []broker.Broker
	for _, b := range s.listBrokers(p.ID, brokerQuery{Status: "eligible", AnyRegion: g.EUPicked}) {
		if strings.TrimSpace(b.Email) == "" {
			continue
		}
		letters = append(letters, b.Broker)
		g.Total++
		if b.InRegions(eu) {
			g.Region++
		}
	}
	g.Fields = template.WidestFields(cfg.Options, p.Profile, cfg.RequestTemplate(p.Profile), letters)
	g.Now = g.Total
	if g.EUPicked {
		g.Now = g.Region
	}
	code, _ := country.Code(p.Country)
	undecided := actions.RegionNoteFor(s.brokers(), cfg, p.Country) != nil || (g.EUPicked && code != "US")
	g.AskScope = g.Choices && undecided && g.Region != g.Total
	if g.Choices && s.BrokerOverride == "" && cfg.Options.BrokerFile == "" && !strings.EqualFold(cfg.Options.BrokerList, "verified") {
		if db, err := broker.LoadList("", "", "verified"); err == nil {
			g.verified = db
			for _, b := range s.listBrokers(p.ID, brokerQuery{Status: "eligible", AnyRegion: g.EUPicked, From: db.Brokers}) {
				if strings.TrimSpace(b.Email) == "" {
					continue
				}
				g.Verified++
				if b.InRegions(eu) {
					g.VerifiedRegion++
				}
			}
		}
	}
	return g
}

// handleAPISendGate records that the active profile has read the card, with the
// scope picked on it.
func (s *Server) handleAPISendGate(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	active := s.activeProfile(r)
	defer s.lockConfig()()
	cfg := s.getConfig()
	if gate := s.sendGateFor(cfg, active); gate != nil {
		scope := r.FormValue("scope")
		if gate.AskScope && scope != "eu" && scope != "all" {
			http.Error(w, "choose who gets your requests", http.StatusBadRequest)
			return
		}
		newCfg := *cfg
		newCfg.Options.NoticesSeen = append(slices.Clone(newCfg.Options.NoticesSeen), sendGateID(active.ID))
		if gate.AskScope {
			newCfg.Options.Regions = nil
			if scope == "eu" {
				newCfg.Options.Regions = []string{"eu"}
			}
		}
		if gate.Choices {
			newCfg.Options.MinimalDetails = r.FormValue("minimal_details") != ""
		}
		startSmall := gate.Verified > 0 && r.FormValue("start_small") != ""
		if startSmall {
			newCfg.Options.BrokerList = "verified"
		}
		if err := s.saveConfig(&newCfg); err != nil {
			http.Error(w, "failed to save configuration: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.useConfig(&newCfg)
		if startSmall {
			s.brokerDB.Store(gate.verified)
		}
	}
	http.Redirect(w, r, "/brokers", http.StatusSeeOther)
}
