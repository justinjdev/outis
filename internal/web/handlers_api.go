// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// API handlers

func (s *Server) handleAPIBrokers(w http.ResponseWriter, r *http.Request) {
	q := brokerQueryFrom(r)
	brokers := s.listBrokers(s.activeProfile(r).ID, q)

	shown, limit := pageOfBrokers(r, brokers)
	hidden, country := s.countryHidden(s.activeProfile(r).ID)
	if q.AllCountries {
		hidden = 0
	}
	s.renderPartial(w, "partials/broker-list.html", map[string]interface{}{
		"Brokers":       shown,
		"Limit":         limit,
		"CountryHidden": hidden,
		"Country":       country,
		"Filtered":      len(brokers),
		"Total":         s.brokerTotal(),
		"ShowExcluded":  q.ShowExcluded,
	})
}

// handleAPIBrokerStatus returns one broker's status badge, with OOB swaps for
// the mobile badge and the row's buttons. An active send refreshes this one
// row, not the whole table.
func (s *Server) handleAPIBrokerStatus(w http.ResponseWriter, r *http.Request) {
	row, ok := s.brokerRow(s.activeProfile(r).ID, chi.URLParam(r, "brokerID"))
	if !ok {
		http.Error(w, "Broker not found", http.StatusNotFound)
		return
	}
	s.renderPartial(w, "partials/broker-status-badge.html", row)
}

// handleAPIExcludeBroker adds a broker to Options.ExcludedBrokers so it's
// skipped by every send path (bulk send, per-row send, and job resume on
// startup - see getBrokersWithStatus), and re-renders just that row's
// actions fragment so the brokers page can toggle it without a full reload.
func (s *Server) handleAPIExcludeBroker(w http.ResponseWriter, r *http.Request) {
	s.setBrokerExcluded(w, r, true)
}

// handleAPIIncludeBroker undoes handleAPIExcludeBroker.
func (s *Server) handleAPIIncludeBroker(w http.ResponseWriter, r *http.Request) {
	s.setBrokerExcluded(w, r, false)
}

func (s *Server) setBrokerExcluded(w http.ResponseWriter, r *http.Request, exclude bool) {
	brokerID := chi.URLParam(r, "brokerID")
	b := s.brokerFor(r, brokerID)
	if b == nil {
		http.Error(w, "Broker not found", http.StatusNotFound)
		return
	}

	if err := s.excludeBroker(b.ID, exclude); err != nil {
		http.Error(w, "Failed to save configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}

	row, _ := s.brokerRow(s.activeProfile(r).ID, b.ID)
	s.renderPartial(w, "partials/broker-actions.html", row)
}

// excludeBroker leaves one broker out in the configuration, or takes it back.
func (s *Server) excludeBroker(brokerID string, exclude bool) error {
	// Load-copy-mutate-store, same pattern as handleSettingsInbox - s.config
	// is read concurrently by other handlers and background send-job
	// goroutines, so the pointer from getConfig() must never be mutated in
	// place.
	defer s.lockConfig()()
	cfg := s.getConfig()
	if cfg == nil {
		cfg = &config.Config{}
	}
	newCfg := *cfg

	id := strings.ToLower(brokerID)
	var updated []string
	found := false
	for _, e := range newCfg.Options.ExcludedBrokers {
		if strings.ToLower(e) == id {
			found = true
			if exclude {
				updated = append(updated, e) // already excluded, keep as-is
			}
			continue // drop it when including
		}
		updated = append(updated, e)
	}
	if exclude && !found {
		updated = append(updated, id)
	}
	newCfg.Options.ExcludedBrokers = updated

	if err := s.saveConfig(&newCfg); err != nil {
		return err
	}
	s.config.Store(&newCfg)
	return nil
}

func (s *Server) handleAPIDeleteFailed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.historyStore == nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Database not available"})
		return
	}

	deleted, err := s.historyStore.DeleteByStatus(s.activeProfile(r).ID, history.StatusFailed)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"deleted": deleted,
		"message": fmt.Sprintf("Deleted %d failed records", deleted),
	})
}

// handleAPIDeleteAllHistory backs Settings > Danger Zone > "Clear selected
// data". ?what= lists what to clear: "requests" (send history, the default)
// and/or "accounts" (the account checklist marks). The broker database,
// config and inbox-classified responses are never touched.
func (s *Server) handleAPIDeleteAllHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}

	if s.historyStore == nil {
		fail(http.StatusInternalServerError, "Database not available")
		return
	}
	what := strings.Split(r.URL.Query().Get("what"), ",")
	if r.URL.Query().Get("what") == "" {
		what = []string{"requests"}
	}
	for _, x := range what {
		if x != "requests" && x != "accounts" && x != "listing_checks" {
			fail(http.StatusBadRequest, "unknown data: "+x)
			return
		}
	}

	id := s.activeProfile(r).ID
	var parts []string
	var deleted int64
	if slices.Contains(what, "requests") {
		n, err := s.historyStore.DeleteAllHistory(id)
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		deleted = n
		parts = append(parts, fmt.Sprintf("%d history record(s)", n))
	}
	if slices.Contains(what, "accounts") {
		n, err := s.historyStore.DeleteAccountMarks(id)
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		parts = append(parts, fmt.Sprintf("%d account mark(s)", n))
	}
	if slices.Contains(what, "listing_checks") {
		n, err := s.historyStore.DeleteListingChecks(id)
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		parts = append(parts, fmt.Sprintf("%d listing check(s)", n))
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"deleted": deleted, "message": "Deleted " + strings.Join(parts, " and ")})
}
