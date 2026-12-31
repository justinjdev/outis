// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/schedule"
	"github.com/drumandbytes/delistd/internal/template"
)

// brokerKinds names the broker categories for people.
var brokerKinds = map[string]string{
	"marketing": "Marketing and advertising", "people-search": "People search", "background-check": "Background checks",
	"financial-b2b": "Finance and business", "data-intermediary": "Data exchanges", "ai-provider": "AI companies",
	"requires-id": "Ask for ID first", broker.DeviceIDCategory: "Know devices, not names",
}

type brokerKind struct {
	Name    string
	Brokers []BrokerWithStatus
}

// everyoneView is the part of the Letters page about the brokers that are too
// many to read one letter each: one approval, then the cycles do the rest.
type everyoneView struct {
	Total, Written, Left int
	Kinds                []brokerKind
	Sample               letter
	Fields               []string
	Limit, Days          int
	Token                string // identifies every letter there is to send, for the approval
	On, Automatic        bool
	Next                 time.Time // zero when a run is due now
}

// everyoneRows are the brokers besides the operators that a letter can reach.
func (s *Server) everyoneRows(profileID string) []BrokerWithStatus {
	return slices.DeleteFunc(s.listBrokers(profileID, brokerQuery{}), func(b BrokerWithStatus) bool {
		return strings.TrimSpace(b.Email) == "" || slices.Contains(broker.OperatorIDs, b.ID)
	})
}

func written(b BrokerWithStatus) bool { return b.Status != "never" && b.Status != "failed" }

// everyone is nil when the list has no such broker.
func (s *Server) everyone(cfg *config.Config, p config.NamedProfile) (*everyoneView, error) {
	rows := s.everyoneRows(p.ID)
	if len(rows) == 0 {
		return nil, nil
	}
	v := &everyoneView{Total: len(rows), Limit: cfg.AutoDailyLimit(), On: cfg.Schedule.SendsFor(p.ID), Automatic: cfg.Schedule.Enabled || s.osInstalled()}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q", p.ID, cfg.EmailForProfile(p).From)
	kinds := map[string][]BrokerWithStatus{}
	for _, b := range rows {
		kinds[b.Category] = append(kinds[b.Category], b)
		if written(b) {
			v.Written++
			continue
		}
		msg, err := s.letterFor(p, b.Broker).Render(s.tmplEngine, p.Profile, b.Broker)
		if err != nil {
			return nil, fmt.Errorf("letter to %s: %w", b.Name, err)
		}
		_, _ = fmt.Fprintf(h, " %q %q %q %q", b.ID, b.Email, msg.Subject, msg.Body)
		if v.Left++; v.Left == 1 {
			v.Sample = letter{BrokerWithStatus: b, Subject: msg.Subject, Body: msg.Body}
			v.Fields = template.LetterFields(p.Profile, cfg.RequestTemplate(p.Profile), s.tmplEngine.DetailsFor(p.Profile, b.Broker))
		}
	}
	v.Token = hex.EncodeToString(h.Sum(nil))
	v.Days = (v.Left + v.Limit - 1) / v.Limit
	for id, brokers := range kinds {
		name := brokerKinds[id]
		if name == "" {
			name = id
		}
		slices.SortFunc(brokers, func(a, b BrokerWithStatus) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		v.Kinds = append(v.Kinds, brokerKind{Name: name, Brokers: brokers})
	}
	slices.SortFunc(v.Kinds, func(a, b brokerKind) int {
		return cmp.Or(cmp.Compare(len(b.Brokers), len(a.Brokers)), strings.Compare(a.Name, b.Name))
	})
	if s.osInstalled() {
		v.Next = schedule.NextOSRunEvery(time.Now(), cfg.Schedule.IntervalHours)
	} else if st, err := schedule.LoadState(s.dataDir); err == nil && st != nil {
		if next := st.LastRun.Add(schedule.IntervalFor(cfg.Schedule.IntervalHours)); next.After(time.Now()) {
			v.Next = next
		}
	}
	return v, nil
}

// handleLettersEveryone starts or stops writing to every other broker for the
// active profile. A start counts only for the letters the page stood for.
func (s *Server) handleLettersEveryone(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	code, refusal := s.setEveryone(s.activeProfile(r), r.PostFormValue("action"), r.PostFormValue("everyone"))
	if refusal != "" {
		s.renderLetters(w, r, code, refusal, nil)
		return
	}
	http.Redirect(w, r, "/letters#everyone", http.StatusSeeOther)
}

func (s *Server) setEveryone(p config.NamedProfile, action, token string) (code int, refusal string) {
	defer s.lockConfig()()
	cfg := s.getConfig()
	if cfg == nil || !cfg.HasProfile() {
		return http.StatusBadRequest, "Finish setup first."
	}
	newCfg := *cfg
	newCfg.Schedule.AllBrokers = slices.DeleteFunc(slices.Clone(cfg.Schedule.AllBrokers), func(id string) bool { return id == p.ID })
	switch action {
	case "start":
		if lettersBlock(cfg, p) != "" {
			return http.StatusBadRequest, "Nothing was started, because Outis can’t send your letters yet."
		}
		v, err := s.everyone(cfg, p)
		if err != nil {
			return http.StatusInternalServerError, "Could not write the letters: " + err.Error()
		}
		if v == nil || v.Token != token {
			return http.StatusConflict, "Nothing was started. The letters changed since this page was opened. Check them again below."
		}
		newCfg.Schedule.AllBrokers = append(newCfg.Schedule.AllBrokers, p.ID)
		newCfg.Schedule.Enabled = true
		// the page said what "Before your first send" says
		if id := sendGateID(p.ID); !slices.Contains(cfg.Options.NoticesSeen, id) {
			newCfg.Options.NoticesSeen = append(slices.Clone(cfg.Options.NoticesSeen), id)
		}
	case "stop":
		newCfg.Schedule.SendRequests = false
	default:
		return http.StatusBadRequest, "Unknown action."
	}
	if err := s.saveConfig(&newCfg); err != nil {
		return http.StatusInternalServerError, "Could not save that: " + err.Error()
	}
	s.useConfig(&newCfg)
	return http.StatusOK, ""
}
