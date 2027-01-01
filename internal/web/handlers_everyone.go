// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"net/http"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
)

func (s *Server) everyoneRows(profileID string) (rows []BrokerWithStatus) {
	_ = s.read(func(e *actions.Env) (err error) { rows, err = e.EveryoneRows(profileID); return err })
	return rows
}

func written(b BrokerWithStatus) bool { return actions.Written(b) }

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
	if action != "start" && action != "stop" {
		return http.StatusBadRequest, "Unknown action."
	}
	err := s.act().SetEveryone(p, action == "start", token)
	var r actions.Refusal
	switch {
	case err == nil:
		return http.StatusOK, ""
	case !errors.As(err, &r):
		return http.StatusInternalServerError, "Could not save that: " + err.Error()
	case r.Kind == actions.Changed:
		return http.StatusConflict, r.Text
	}
	return http.StatusBadRequest, r.Text
}
