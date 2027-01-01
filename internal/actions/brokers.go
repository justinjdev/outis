// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// BrokerKinds names the broker categories for people.
var BrokerKinds = map[string]string{
	"marketing": "Marketing and advertising", "people-search": "People search", "background-check": "Background checks",
	"financial-b2b": "Finance and business", "data-intermediary": "Data exchanges", "ai-provider": "AI companies",
	"requires-id": "Ask for ID first", broker.DeviceIDCategory: "Know devices, not names",
}

// Stats are the dashboard's headline numbers.
type Stats struct {
	TotalBrokers int
	Sent         int
	Failed       int
	Pending      int
}

// BrokerWithStatus is a broker plus what the active profile's history says
// about it.
type BrokerWithStatus struct {
	broker.Broker
	Status     string // "never", "sent" or "failed"
	LastSent   string // formatted date, empty when never sent
	TotalSent  int
	Excluded   bool // excluded by the config's ExcludedBrokers or ExcludedCategories
	ManualMode bool // send_mode is manual: rows offer "Email" and "Mark sent" instead of "Send"
	Waiting    bool // emailed within its resend wait: the row offers no Send
	LastSentAt time.Time
	Stage      history.PipelineStatus // where the company's reply to the last letter stands

	// "Check if listed": only for people-search and background-check brokers
	// the profile has contacted. CheckLink is built per render from the
	// profile and never stored or fetched; CheckKind is "search" or "website".
	CanCheck      bool
	CheckLink     string
	CheckKind     string
	LastCheck     string // history.CheckListed, ...; empty when never checked
	LastCheckDate string
	ListedAgain   bool // latest check is "listed" and newer than the last send
}

// BrokerQuery narrows the broker list. Text fields are matched
// case-insensitively and may be empty.
type BrokerQuery struct {
	Search, Category, Region string
	// Status is one of never/pending, sent, failed, eligible (not sent within
	// the resend wait); anything else, including "all", keeps everyone.
	Status       string
	Only, Skip   []string        // broker IDs: when Only is set nothing else is listed; Skip marks IDs excluded for this run
	MissingEmail bool            // only brokers with no contact address
	ShowExcluded bool            // keep excluded brokers, with Excluded set, instead of dropping them
	AllCountries bool            // keep brokers that only handle other countries than the profile's
	From         []broker.Broker // list these instead of the loaded ones
	AnyRegion    bool            // ignore the configured regions
}

func lowerSet(items []string, trim bool) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, it := range items {
		if trim {
			it = strings.TrimSpace(it)
		}
		set[strings.ToLower(it)] = true
	}
	return set
}

func clean(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// BrokersFor applies q the same way the automatic cycle's broker filter does:
// config exclusions, the profile's country and the configured regions all
// count. Without the history every broker would look unwritten, so an error
// reading it is returned.
func (e *Env) BrokersFor(profileID string, q BrokerQuery) ([]BrokerWithStatus, error) {
	var statuses map[string]history.BrokerStatus
	if e.Store != nil {
		var err error
		if statuses, err = e.Store.GetAllBrokerStatuses(profileID); err != nil {
			return nil, err
		}
	}

	var excludedKeys, regions map[string]bool // nil sets match nothing
	var country string
	var fields broker.SearchFields
	manual := false
	var recheck time.Duration
	if cfg := e.Cfg; cfg != nil {
		if p, err := cfg.GetProfile(profileID); err == nil {
			country = p.Country
			fields = p.SearchFields()
		}
		excludedKeys = lowerSet(cfg.Options.ExcludedBrokers, false) // by ID or by name
		if !q.AnyRegion {
			regions = broker.Set(cfg.Options.Regions)
		}
		manual = cfg.IsManualSend()
		recheck = cfg.Options.ResendRecheck()
	}

	excludedCategories := lowerSet(e.Cfg.SkippedCategories([]string{q.Category}, q.Only), true)

	search, category, region, status := clean(q.Search), clean(q.Category), clean(q.Region), clean(q.Status)
	only, skip := broker.Set(q.Only), broker.Set(q.Skip)

	now := time.Now()
	var out []BrokerWithStatus
	from := q.From
	if from == nil {
		from = e.Brokers.Brokers
	}
	for _, b := range from {
		b = b.For(country)
		id := strings.ToLower(b.ID)
		if len(only) > 0 && !only[id] {
			continue
		}
		excluded := excludedKeys[id] || excludedKeys[strings.ToLower(b.Name)] ||
			excludedCategories[strings.ToLower(b.Category)] || skip[id]
		if excluded && !q.ShowExcluded {
			continue
		}
		if search != "" && !containsAnyFold(search, id, b.Name, b.Email) {
			continue
		}
		if category != "" && strings.ToLower(b.Category) != category {
			continue
		}
		if (!q.AllCountries && !b.AppliesTo(country)) || !b.InRegions(regions) {
			continue
		}
		if region != "" && strings.ToLower(b.Region) != region {
			continue
		}
		if q.MissingEmail && b.Email != "" {
			continue
		}

		row := BrokerWithStatus{Broker: b, Status: "never", Excluded: excluded, ManualMode: manual}
		var st *history.BrokerStatus
		if h, ok := statuses[b.ID]; ok {
			st = &h
			row.Status, row.TotalSent, row.LastSentAt, row.Stage = string(h.Status), h.TotalSent, h.LastSent, h.Pipeline
			if !h.LastSent.IsZero() {
				row.LastSent = h.LastSent.Format("Jan 2, 2006")
			}
		}
		row.Waiting = !history.MatchesFilter("eligible", st, now, recheck)
		if !history.MatchesFilter(status, st, now, recheck) {
			continue
		}
		if st != nil && st.TotalSent > 0 && b.HasNameSearch() {
			row.CanCheck, row.CheckLink, row.CheckKind = true, b.Website, "website"
			if l, ok := b.SearchLink(fields); ok {
				row.CheckLink, row.CheckKind = l, "search"
			}
			if st.LastCheck != "" {
				row.LastCheck, row.LastCheckDate = st.LastCheck, st.LastCheckAt.Format("2006-01-02")
				row.ListedAgain = st.LastCheck == history.CheckListed && st.LastCheckAt.After(st.LastSent)
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// BrokerFor is the broker with id as p may contact it, or nil.
func (e *Env) BrokerFor(p config.NamedProfile, id string) *broker.Broker {
	b := e.Brokers.FindByID(id)
	if b == nil {
		return nil
	}
	local := b.For(p.Country)
	return &local
}

// BrokerRow is one broker as its row on the brokers page shows it, whatever
// the regions, country and exclusions say. ok is false when there is none.
func (e *Env) BrokerRow(profileID, id string) (row BrokerWithStatus, ok bool, err error) {
	rows, err := e.BrokersFor(profileID, BrokerQuery{Only: []string{id}, ShowExcluded: true, AllCountries: true, AnyRegion: true})
	if err != nil || len(rows) == 0 {
		return BrokerWithStatus{}, false, err
	}
	return rows[0], true, nil
}

// containsAnyFold reports whether needle (already lowercase) is in any field.
func containsAnyFold(needle string, fields ...string) bool {
	return slices.ContainsFunc(fields, func(f string) bool { return strings.Contains(strings.ToLower(f), needle) })
}

// BrokerTotal is the broker count the pages show: the whole list minus the
// categories skipped by default.
func (e *Env) BrokerTotal() int {
	n := len(e.Brokers.Brokers)
	gate := broker.Set(e.Cfg.DefaultGate(nil, nil))
	for _, b := range e.Brokers.Brokers {
		if gate[strings.ToLower(b.Category)] {
			n--
		}
	}
	return n
}

// Stats are the headline numbers for the profile.
func (e *Env) Stats(profileID string) (Stats, error) {
	st := Stats{TotalBrokers: e.BrokerTotal()}
	var requests int // also holds unconfirmed sends, which are not pending
	if e.Store != nil {
		var err error
		if requests, st.Sent, st.Failed, err = e.Store.GetStats(profileID); err != nil {
			return Stats{}, err
		}
	}
	st.Pending = max(st.TotalBrokers-requests, 0)
	return st, nil
}

// ListingCounts counts brokers whose newest check is "listed" and newer than
// the last send, and brokers whose newest check is "not found".
func (e *Env) ListingCounts(profileID string) (again, gone int, err error) {
	if e.Store == nil {
		return 0, 0, nil
	}
	statuses, err := e.Store.GetAllBrokerStatuses(profileID)
	for _, st := range statuses {
		switch {
		case st.LastCheck == history.CheckNotFound:
			gone++
		case st.LastCheck == history.CheckListed && st.LastCheckAt.After(st.LastSent):
			again++
		}
	}
	return again, gone, err
}

// OperatorRows are the operator companies as the profile may contact them, in
// OperatorIDs order. They come from the built-in list unless the command
// line named one.
func (e *Env) OperatorRows(profileID string) ([]BrokerWithStatus, error) {
	from := e.Brokers.Brokers
	if e.BrokerOverride == "" {
		db, err := broker.BuiltIn()
		if err != nil {
			return nil, err
		}
		from = db.Brokers
	}
	if len(from) == 0 {
		return nil, nil
	}
	rows, err := e.BrokersFor(profileID, BrokerQuery{Only: broker.OperatorIDs, ShowExcluded: true, From: from})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b BrokerWithStatus) int {
		return slices.Index(broker.OperatorIDs, a.ID) - slices.Index(broker.OperatorIDs, b.ID)
	})
	return rows, nil
}

// CanWrite reports whether a letter can go to b now.
func CanWrite(b BrokerWithStatus) bool {
	return !b.Excluded && !b.Waiting && strings.TrimSpace(b.Email) != ""
}

// EveryoneRows are the brokers besides the operators that a letter can reach.
func (e *Env) EveryoneRows(profileID string) ([]BrokerWithStatus, error) {
	rows, err := e.BrokersFor(profileID, BrokerQuery{})
	return slices.DeleteFunc(rows, func(b BrokerWithStatus) bool {
		return strings.TrimSpace(b.Email) == "" || slices.Contains(broker.OperatorIDs, b.ID)
	}), err
}

// Written reports whether b has a letter that went out, or may have.
func Written(b BrokerWithStatus) bool { return b.Status != "never" && b.Status != "failed" }
