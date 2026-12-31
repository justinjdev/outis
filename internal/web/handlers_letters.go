// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/country"
)

// letter is one operator on the Letters page. Subject and Body are set only
// when it can be written to now.
type letter struct {
	BrokerWithStatus
	Subject, Body string
	Ticked        bool
}

const lettersChangedMsg = "Nothing was sent. The letters changed since this page was opened. Check them again below."

// inUS reports whether the operator letters, which go to companies running US
// people-search sites, make sense for the profile. Setup leaves the country
// optional, so a Texas address alone counts too.
func inUS(p config.NamedProfile) bool {
	code, _ := country.Code(p.Country)
	return code == "US" || p.InTexas()
}

// operatorRows are the operator companies as the profile may contact them, in
// OperatorIDs order. They come from the built-in list unless serve was started
// with a list of its own.
func (s *Server) operatorRows(profileID string) ([]BrokerWithStatus, error) {
	from := s.brokers().Brokers
	if s.BrokerOverride == "" {
		db, err := broker.BuiltIn()
		if err != nil {
			return nil, err
		}
		from = db.Brokers
	}
	if len(from) == 0 {
		return nil, nil
	}
	rows := s.listBrokers(profileID, brokerQuery{Only: broker.OperatorIDs, ShowExcluded: true, From: from})
	slices.SortStableFunc(rows, func(a, b BrokerWithStatus) int {
		return slices.Index(broker.OperatorIDs, a.ID) - slices.Index(broker.OperatorIDs, b.ID)
	})
	return rows, nil
}

func canWrite(b BrokerWithStatus) bool {
	return !b.Excluded && !b.Waiting && strings.TrimSpace(b.Email) != ""
}

// lettersReady counts the letters the dashboard offers for review.
func (s *Server) lettersReady(p config.NamedProfile) int {
	if !inUS(p) {
		return 0
	}
	rows, err := s.operatorRows(p.ID)
	if err != nil {
		log.Printf("Warning: could not read the built-in broker list: %v", err)
	}
	return len(slices.DeleteFunc(rows, func(b BrokerWithStatus) bool { return !canWrite(b) }))
}

// letters splits the operators into those with a letter to send and the rest.
// shown identifies exactly what the first group says and where it goes, so an
// approval counts only for the text the person had in front of them.
func (s *Server) letters(cfg *config.Config, p config.NamedProfile) (ready, others []letter, shown string, err error) {
	rows, err := s.operatorRows(p.ID)
	if err != nil {
		return nil, nil, "", err
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q", p.ID, cfg.EmailForProfile(p).From)
	for _, b := range rows {
		if !canWrite(b) {
			others = append(others, letter{BrokerWithStatus: b})
			continue
		}
		msg, err := s.letterFor(p, b.Broker).Render(s.tmplEngine, p.Profile, b.Broker)
		if err != nil {
			return nil, nil, "", fmt.Errorf("letter to %s: %w", b.Name, err)
		}
		_, _ = fmt.Fprintf(h, " %q %q %q %q", b.ID, b.Email, msg.Subject, msg.Body)
		ready = append(ready, letter{BrokerWithStatus: b, Subject: msg.Subject, Body: msg.Body, Ticked: true})
	}
	return ready, others, hex.EncodeToString(h.Sum(nil)), nil
}

// lettersBlock is why the letters cannot be sent now: "law", "manual", "email",
// "dryrun", or empty.
func lettersBlock(cfg *config.Config, p config.NamedProfile) string {
	switch {
	case p.InTexas() && cfg.RequestTemplate(p.Country) != "tdpsa":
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

func (s *Server) handleLetters(w http.ResponseWriter, r *http.Request) {
	s.renderLetters(w, r, http.StatusOK, "", nil)
}

// renderLetters shows every letter in full. ticked keeps the person's choice
// after a refusal; nil ticks them all.
func (s *Server) renderLetters(w http.ResponseWriter, r *http.Request, code int, refusal string, ticked []string) {
	cfg := s.getConfig()
	if cfg == nil || !cfg.HasProfile() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	active := s.activeProfile(r)
	ready, others, shown, err := s.letters(cfg, active)
	if err != nil {
		http.Error(w, "Could not write the letters: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if ticked != nil {
		for i := range ready {
			ready[i].Ticked = slices.Contains(ticked, ready[i].ID)
		}
	}
	data := map[string]any{
		"Title": "Letters", "Ready": ready, "Others": others, "Shown": shown, "Refusal": refusal,
		"Block": lettersBlock(cfg, active), "From": cfg.EmailForProfile(active).From, "US": inUS(active),
	}
	if job := s.jobManager.GetActive(active.ID); job != nil {
		data["Running"] = job.ID
	} else if job := s.jobManager.Get(r.URL.Query().Get("job")); job != nil && job.ProfileID == active.ID {
		job.locked(func() {
			data["Result"] = map[string]any{"Sent": job.Sent, "Failed": job.Failed - job.Unconfirmed, "Unconfirmed": job.Unconfirmed, "Error": job.Error, "Cancelled": job.Status == JobStatusCancelled}
		})
	}
	if code != http.StatusOK {
		htmlStatus(w, code)
	}
	s.renderWithCSRF(w, r, "letters.html", data)
}

// handleLettersSend sends the ticked letters, and only if they are still the
// ones the page showed. It does not ask for the "Before your first send" card:
// the person has just read every letter and seen every recipient.
func (s *Server) handleLettersSend(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	picked := slices.Concat([]string{}, r.PostForm["broker"]) // never nil: nil would tick them all
	refuse := func(code int, msg string) { s.renderLetters(w, r, code, msg, picked) }

	cfg := s.getConfig()
	if cfg == nil || !cfg.HasProfile() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	active := s.activeProfile(r)
	switch lettersBlock(cfg, active) {
	case "law":
		refuse(http.StatusConflict, "Nothing was sent. You live in Texas, but the letters cite another law.")
		return
	case "manual", "email":
		refuse(http.StatusBadRequest, "Nothing was sent. There is no email account to send from yet.")
		return
	case "dryrun":
		refuse(http.StatusBadRequest, "Nothing was sent, because options.dry_run is on.")
		return
	}
	if len(picked) == 0 {
		refuse(http.StatusBadRequest, "Tick at least one company first.")
		return
	}
	ready, _, shown, err := s.letters(cfg, active)
	if err != nil {
		http.Error(w, "Could not write the letters: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var toSend []BrokerWithStatus
	for _, l := range ready {
		if slices.Contains(picked, l.ID) {
			toSend = append(toSend, l.BrokerWithStatus)
		}
	}
	if shown != r.PostFormValue("shown") || len(toSend) != len(picked) {
		refuse(http.StatusConflict, lettersChangedMsg)
		return
	}
	if !s.rateLimiter.Allow(rateKey(r, "send-all")) {
		refuse(http.StatusTooManyRequests, "Nothing was sent. Too many tries in a short time, so wait a minute first.")
		return
	}
	job, msg := s.startSendJob(cfg, active, toSend, false)
	if msg != "" {
		refuse(http.StatusConflict, "Nothing new was sent. "+strings.TrimSuffix(msg, ".")+".")
		return
	}
	http.Redirect(w, r, "/letters?job="+job.ID, http.StatusSeeOther)
}
