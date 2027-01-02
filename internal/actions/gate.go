// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"slices"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
)

// SendGateID is what options.notices_seen holds once the profile confirmed
// "Before your first send".
func SendGateID(profileID string) string { return "first-send-" + profileID }

// SendGated reports whether this profile still has to confirm what sending does:
// it has never sent anything and has not confirmed. It is true with an error
// when the history can't tell.
func (e *Env) SendGated(profileID string) (bool, error) {
	if e.Cfg == nil || e.Cfg.IsManualSend() || e.Store == nil ||
		slices.Contains(e.Cfg.Options.NoticesSeen, SendGateID(profileID)) {
		return false, nil
	}
	n, err := e.Store.CountSentSince(profileID, time.Time{})
	return err != nil || n == 0, err
}

// AnySendGated is for automation, which sends for every profile.
func (e *Env) AnySendGated() (bool, error) {
	return e.gatedAmong(func(string) bool { return true })
}

// CycleGated is AnySendGated for the profiles automatic cycles send for.
func (e *Env) CycleGated() (bool, error) {
	return e.gatedAmong(func(id string) bool { return e.Cfg.Schedule.SendsFor(id) })
}

func (e *Env) gatedAmong(counts func(profileID string) bool) (bool, error) {
	if e.Cfg == nil {
		return false, nil
	}
	for _, p := range e.Cfg.GetProfiles() {
		if !counts(p.ID) {
			continue
		}
		if gated, err := e.SendGated(p.ID); gated || err != nil {
			return gated, err
		}
	}
	return false, nil
}

// InUS reports whether the operator letters, which go to companies running US
// people-search sites, make sense for the profile.
func InUS(p config.NamedProfile) bool {
	return p.InUS()
}

// LettersBlock is why the letters cannot be sent now: "country", "law", "manual",
// "email", "dryrun", or empty.
func LettersBlock(cfg *config.Config, p config.NamedProfile) string {
	_, wrongLaw := cfg.WrongStateLaw(p.Profile)
	switch {
	case cfg.NeedsCountry(p.Profile):
		return "country"
	case wrongLaw:
		return "law"
	case cfg.IsManualSend():
		return "manual"
	case !cfg.EmailForProfile(p).Configured():
		return "email"
	case cfg.Options.DryRun:
		return "dryrun"
	}
	return ""
}

// EffectiveDailyLimit is the configured limit if positive, else the default.
// Shared by what a page says and what a send does, so they can't disagree.
func EffectiveDailyLimit(cfg *config.Config) int {
	if cfg != nil && cfg.Options.DailySendLimit > 0 {
		return cfg.Options.DailySendLimit
	}
	return config.DefaultDailySendLimit
}

// RegionNote is how many brokers the whole list has for a country, and how
// many with only European and worldwide ones.
type RegionNote struct {
	Country string
	All, EU int
}

// RegionNoteFor is the setup hint for a non-US profile with no regions set:
// what the default mails versus only EU. nil when it would say nothing.
func RegionNoteFor(db *broker.BrokerDatabase, cfg *config.Config, profileCountry string) *RegionNote {
	code, ok := country.Code(profileCountry)
	if cfg == nil || len(cfg.Options.Regions) > 0 || !ok || code == "US" {
		return nil
	}
	all, eu := db.RegionCounts(code)
	if all == eu {
		return nil
	}
	return &RegionNote{Country: country.Name(code), All: all, EU: eu}
}
