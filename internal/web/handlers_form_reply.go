// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/formreply"
	"github.com/drumandbytes/delistd/internal/schedule"
)

// handleFormReply approves the reply to "use our web form", or stops it. An
// approval counts only for the wording the page showed.
func (s *Server) handleFormReply(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	approved := ""
	switch r.PostFormValue("action") {
	case "approve":
		approved = formreply.Digest()
		if r.PostFormValue("wording") != approved {
			s.renderLetters(w, r, http.StatusConflict, "The reply was not turned on. Its wording changed since this page was opened. Read it again below.", nil)
			return
		}
	case "stop":
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	defer s.lockConfig()()
	if cfg := s.getConfig(); cfg != nil {
		newCfg := *cfg
		newCfg.Options.FormReplyApproved = approved
		if err := s.saveConfig(&newCfg); err != nil {
			http.Error(w, "failed to save configuration: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.useConfig(&newCfg)
	}
	http.Redirect(w, r, "/letters#form-reply", http.StatusSeeOther)
}

// sendFormReplies runs after a mailbox check from the web UI and writes what it
// did above the result. A send already under way makes it wait for the next one.
func (s *Server) sendFormReplies(w io.Writer, r *http.Request) {
	cfg, active := s.getConfig(), s.activeProfile(r)
	if !formreply.Approved(cfg) {
		return
	}
	s.cycleMu.Lock()
	release, locked, err := schedule.TryLock(s.dataDir)
	busy := err != nil || !locked || s.cycleRunning || s.jobManager.GetActive(active.ID) != nil
	s.cycleMu.Unlock()
	if locked {
		defer release()
	}
	if busy {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	from := cfg.EmailForProfile(active)
	sent, err := formreply.Run(ctx, cfg, s.historyStore, active, s.brokers().Brokers, email.NewSMTPSender(from.SMTP, from.From), time.Now())
	if len(sent) > 0 {
		_, _ = fmt.Fprintf(w, `<div class="alert alert-success mb-2" translate="no" lang="en">Asked %s to handle your request by email, not on a web form.</div>`, template.HTMLEscapeString(strings.Join(sent, ", ")))
	}
	if err != nil {
		_, _ = fmt.Fprintf(w, `<div class="alert alert-warning mb-2" translate="no" lang="en">Could not send every reply about web forms. %s</div>`, template.HTMLEscapeString(err.Error()))
	}
}
