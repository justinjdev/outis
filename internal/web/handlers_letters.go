// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"net/http"
	"slices"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
)

// letter is one operator on the Letters page.
type letter struct {
	actions.Letter
	Ticked bool
}

func inUS(p config.NamedProfile) bool { return actions.InUS(p) }

func (s *Server) operatorRows(profileID string) (rows []BrokerWithStatus, err error) {
	err = s.read(func(e *actions.Env) (err error) { rows, err = e.OperatorRows(profileID); return err })
	return rows, err
}

func canWrite(b BrokerWithStatus) bool { return actions.CanWrite(b) }

func lettersBlock(cfg *config.Config, p config.NamedProfile) string {
	return actions.LettersBlock(cfg, p)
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
	var list actions.LetterList
	var everyone *actions.EveryoneView
	err := s.read(func(e *actions.Env) (err error) { list, err = e.Letters(active); return err })
	if err == nil {
		err = s.read(func(e *actions.Env) (err error) { everyone, err = e.Everyone(active); return err })
	}
	if err != nil {
		http.Error(w, "Could not write the letters: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var ready []letter
	for _, l := range list.Ready {
		ready = append(ready, letter{l, ticked == nil || slices.Contains(ticked, l.ID)})
	}
	law, _ := cfg.WrongStateLaw(active.Profile)
	data := map[string]any{
		"Title": "Letters", "Ready": ready, "Others": list.Others, "Shown": list.Shown, "Everyone": everyone, "Refusal": refusal,
		"Block": lettersBlock(cfg, active), "Law": law, "From": cfg.EmailForProfile(active).From, "US": inUS(active),
		"FormReply": formreply.Preview(active), "FormReplyOn": formreply.Approved(cfg), "Wording": formreply.Digest(), "Inbox": cfg.InboxForProfile(active).Enabled,
	}
	if job := s.jobManager.GetActive(active.ID); job != nil {
		data["Running"] = job.ID
	} else if job := s.jobManager.Get(r.URL.Query().Get("job")); job != nil && job.ProfileID == active.ID {
		job.Locked(func() {
			data["Result"] = map[string]any{"Sent": job.Sent, "Failed": job.Failed - job.Unconfirmed, "Unconfirmed": job.Unconfirmed, "Error": job.Error, "Cancelled": job.Status == JobStatusCancelled, "Skipped": job.Skipped}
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
	shown := r.PostFormValue("shown")
	_, err := s.act().Due(active, picked, shown)
	if err == nil && !s.rateLimiter.Allow(rateKey(r, "send-all")) { // a form that can't be sent is not a try
		refuse(http.StatusTooManyRequests, "Nothing was sent. Too many tries in a short time, so wait a minute first.")
		return
	}
	var job *Job
	if err == nil {
		job, err = s.startSend(func(e *actions.Env) (*Job, error) { return e.StartSend(active, picked, shown, s.jobManager) })
	}
	var refused actions.Refusal
	switch {
	case err == nil:
		http.Redirect(w, r, "/letters?job="+job.ID, http.StatusSeeOther)
	case !errors.As(err, &refused):
		http.Error(w, "Could not write the letters: "+err.Error(), http.StatusInternalServerError)
	case refused.Kind == actions.Busy:
		refuse(http.StatusConflict, "Nothing new was sent. "+refused.Text)
	case refused.Kind == actions.Invalid, slices.Contains([]string{"manual", "email", "dryrun"}, lettersBlock(cfg, active)):
		refuse(http.StatusBadRequest, refused.Text)
	default:
		refuse(http.StatusConflict, refused.Text)
	}
}
