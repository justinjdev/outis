// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/history"
)

type (
	Stats            = actions.Stats
	BrokerWithStatus = actions.BrokerWithStatus
	brokerQuery      = actions.BrokerQuery
)

// listBrokers is Env.BrokersFor for a page; see read for a history error.
// Never send to what it returns: use Env.BrokersFor, which fails instead of
// showing companies as never written to.
func (s *Server) listBrokers(profileID string, q brokerQuery) (rows []BrokerWithStatus) {
	_ = s.read(func(e *actions.Env) (err error) { rows, err = e.BrokersFor(profileID, q); return err })
	return rows
}

// brokerFor is the broker with id as the active profile may contact it, or nil.
func (s *Server) brokerFor(r *http.Request, id string) *broker.Broker {
	return s.act().BrokerFor(s.activeProfile(r), id)
}

func (s *Server) brokerRow(profileID, id string) (row BrokerWithStatus, ok bool) {
	_ = s.read(func(e *actions.Env) (err error) { row, ok, err = e.BrokerRow(profileID, id); return err })
	return row, ok
}

// countryHidden counts the brokers the profile's country rules out, for the
// "N hidden" note on the brokers page; zero when no country is set.
func (s *Server) countryHidden(profileID string) (n int, country string) {
	cfg := s.getConfig()
	if cfg == nil {
		return 0, ""
	}
	p, err := cfg.GetProfile(profileID)
	if err != nil || p.Country == "" {
		return 0, ""
	}
	for _, b := range s.brokers().Brokers {
		if !b.AppliesTo(p.Country) {
			n++
		}
	}
	return n, p.Country
}

func (s *Server) brokerTotal() int { return s.act().BrokerTotal() }

func (s *Server) uniqueValues(get func(broker.Broker) string) []string {
	seen := map[string]bool{}
	var out []string
	for _, b := range s.brokers().Brokers {
		if v := get(b); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) getUniqueCategories() []string {
	return s.uniqueValues(func(b broker.Broker) string { return b.Category })
}

func (s *Server) getUniqueRegions() []string {
	return s.uniqueValues(func(b broker.Broker) string { return b.Region })
}

func (s *Server) getStats(profileID string) (st Stats) {
	_ = s.read(func(e *actions.Env) (err error) { st, err = e.Stats(profileID); return err })
	return st
}

func (s *Server) listingCounts(profileID string) (again, gone int) {
	_ = s.read(func(e *actions.Env) (err error) { again, gone, err = e.ListingCounts(profileID); return err })
	return again, gone
}

func (s *Server) getRecentHistory(profileID string, limit int) []history.Record {
	if s.historyStore == nil {
		return nil
	}
	records, _ := s.historyStore.GetRecentRequests(profileID, limit)
	return records
}
