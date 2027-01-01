// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
)

// aiLetter is a fixed letter in Settings.
type aiLetter struct {
	aireply.Letter
	Text, Wording string
	On            bool
}

type aiChoice struct {
	aireply.Choice
	On bool
}

// aiSettings is the AI replies section of Settings. It never holds the key.
type aiSettings struct {
	On, HasKey, Inbox, Texas, Daily bool
	Spent, Limit, DailyTo, OwnEmail string
	LimitMax                        string // the saved limit when the file holds more than can be set here
	Letters                         []aiLetter
	Choices                         []aiChoice
}

func (s *Server) aiSettings(cfg *config.Config, p config.NamedProfile) aiSettings {
	ai := cfg.AIReplies
	v := aiSettings{On: ai.Active(), HasKey: ai.APIKey != "", Inbox: cfg.InboxForProfile(p).Enabled, Texas: p.InTexas(), Daily: !ai.NoDailyEmail, DailyTo: ai.DailyTo, OwnEmail: p.Email,
		Limit: strconv.FormatFloat(ai.Limit(), 'f', -1, 64), Spent: "an unknown amount"}
	v.LimitMax = "1000"
	if actions.CheckSetting("ai_replies.monthly_limit", v.Limit) != nil && ai.Limit() > 1000 {
		v.LimitMax = v.Limit
	}
	if s.historyStore != nil {
		if spent, err := aireply.Spent(s.historyStore, time.Now()); err == nil {
			v.Spent = fmt.Sprintf("$%.2f", spent)
		}
	}
	for _, l := range aireply.Letters {
		v.Letters = append(v.Letters, aiLetter{l, aireply.Preview(l.ID, p), aireply.Digest(l.ID), aireply.Approved(cfg, l.ID)})
	}
	for _, c := range aireply.Choices() {
		v.Choices = append(v.Choices, aiChoice{c, slices.Contains(ai.Allow, c.ID)})
	}
	return v
}

// handleSettingsAI changes the AI replies settings. A letter's approval counts
// only for the wording the page showed.
func (s *Server) handleSettingsAI(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	answer := func(msg string, ok bool) {
		s.renderSettings(w, r, map[string]any{"AIMessage": msg, "AISuccess": ok})
	}
	if cfg := s.getConfig(); cfg == nil || !cfg.HasProfile() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	var change func(ai *config.AIReplies) error
	msg := ""
	switch action := r.PostFormValue("action"); action {
	case "key":
		key := strings.TrimSpace(r.PostFormValue("key"))
		if key == "" || strings.ContainsAny(key, " \t\r\n") {
			answer("Paste your key first. It is one long word that starts with sk-ant-.", false)
			return
		}
		change = func(ai *config.AIReplies) error { ai.APIKey, ai.On = key, true; return nil }
		msg = "Key saved. Claude reads new replies from the next mailbox check on."
	case "on":
		change = func(ai *config.AIReplies) error {
			if ai.APIKey == "" {
				return actions.Refusal{Kind: actions.Blocked, Text: "Paste your key first."}
			}
			ai.On = true
			return nil
		}
		msg = "On. Claude reads new replies from the next mailbox check on."
	case "off":
		change = func(ai *config.AIReplies) error { ai.On = false; return nil }
		msg = "Off. Nothing goes to Anthropic. Your key stays saved."
	case "forget":
		change = func(ai *config.AIReplies) error { ai.On, ai.APIKey = false, ""; return nil }
		msg = "Off, and your key is deleted from this computer."
	case "approve", "stop":
		id := r.PostFormValue("letter")
		if !slices.ContainsFunc(aireply.Letters, func(l aireply.Letter) bool { return l.ID == id }) {
			http.Error(w, "unknown letter", http.StatusBadRequest)
			return
		}
		digest := aireply.Digest(id)
		msg = "Outis no longer sends that letter by itself."
		if action == "approve" {
			if r.PostFormValue("wording") != digest {
				htmlStatus(w, http.StatusConflict)
				answer("The letter was not approved. Its wording changed since this page was opened. Read it again.", false)
				return
			}
			msg = "Approved. Outis sends that letter by itself when it applies."
		}
		change = func(ai *config.AIReplies) error {
			ai.Letters = slices.DeleteFunc(slices.Clone(ai.Letters), func(d string) bool { return d == digest })
			if action == "approve" {
				ai.Letters = append(ai.Letters, digest)
			}
			return nil
		}
	case "save":
		limit, limitErr := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue("limit")), 64)
		if limitErr == nil && limit != 0 {
			limitErr = actions.CheckSetting("ai_replies.monthly_limit", r.PostFormValue("limit"))
		}
		to := strings.TrimSpace(r.PostFormValue("daily_to"))
		if a, err := mail.ParseAddress(to); to != "" && (err != nil || a.Address != to) {
			answer("Nothing was saved. The place for the daily email is not an email address.", false)
			return
		}
		change = func(ai *config.AIReplies) error {
			if limit != ai.Limit() && (limitErr != nil || limit == 0) { // the file may hold more than can be set here
				return actions.Refusal{Kind: actions.Invalid, Text: "Nothing was saved. The monthly limit must be between $1 and $1000."}
			}
			ai.DailyTo = to
			ai.MonthlyLimit, ai.NoDailyEmail, ai.Allow = limit, r.PostFormValue("daily") == "", nil
			for _, c := range aireply.Choices() {
				if slices.Contains(r.PostForm["allow"], c.ID) {
					ai.Allow = append(ai.Allow, c.ID)
				}
			}
			return nil
		}
		msg = "Saved."
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if err := s.act().Update(func(c *config.Config) error { return change(&c.AIReplies) }); err != nil {
		answer(saveProblem(err), false)
		return
	}
	answer(msg, true)
}
