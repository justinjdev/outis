// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/justinjdev/outis/internal/history"
)

// approvalPreview is the part of a batch preview the approver sees.
type approvalPreview struct {
	PlanID        string            `json:"-"`
	Explained     bool              `json:"-"` // false: shown without an Approve button
	Yes, No       string            `json:"-"`
	Ask           *approvalAsk      `json:"-"`
	BatchID       string            `json:"batch_id"`
	Hidden        int               `json:"hidden"` // invisible characters left out of Ask
	ProfileID     string            `json:"profile_id"`
	Note          string            `json:"note"`
	ProfileFields map[string]string `json:"profile_fields"`
	Tasks         []struct {
		BrokerName string `json:"broker_name"`
		Kind       string `json:"kind"`
		URL        string `json:"url"`
	} `json:"tasks"`
	Emails []struct {
		BrokerID string `json:"broker_id"`
		To       string `json:"to"`
		From     string `json:"from"`
		Subject  string `json:"subject"`
		Body     string `json:"body"`
	} `json:"emails"`
}

// approvalAsk is the question internal/mcpserver puts to the person (its type
// ask). A field or kind added there and not here is refused, not skipped.
type approvalAsk struct {
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	To        string   `json:"to"`
	From      string   `json:"from"`
	Count     int      `json:"count"`
	Companies []string `json:"companies"`
	Details   []string `json:"details"`
	Text      string   `json:"text"`
	Changes   []struct {
		Name   string `json:"name"`
		Before string `json:"before"`
		After  string `json:"after"`
	} `json:"changes"`
	Notes []string `json:"notes"`
}

// hides reports a character the page would not show, so the person would
// approve something other than what they read.
func (q approvalAsk) hides() bool {
	all := slices.Concat([]string{q.Title, q.To, q.From, q.Text}, q.Companies, q.Details, q.Notes)
	for _, c := range q.Changes {
		all = append(all, c.Name, c.Before, c.After)
	}
	return slices.ContainsFunc(all, history.HasHidden)
}

// approvalButtons are the two answers per kind of question.
var approvalButtons = map[string][2]string{
	"batch": {"Allow", "Don't allow"}, "retry": {"Allow", "Don't allow"},
	"reply": {"Send", "Don't send"}, "letters": {"Send", "Don't send"}, "everyone": {"Send", "Don't send"},
	"profile": {"Save", "Don't save"}, "settings": {"Save", "Don't save"}, "file": {"File", "Don't file"},
}

// readApproval never drops a row: one it can't explain can still be declined.
func readApproval(a history.BatchApproval) approvalPreview {
	p := approvalPreview{No: "Don't allow"}
	var raw struct {
		Ask json.RawMessage `json:"ask"`
	}
	err := json.Unmarshal([]byte(a.Preview), &p)
	if err == nil {
		err = json.Unmarshal([]byte(a.Preview), &raw)
	}
	if err == nil && len(raw.Ask) > 0 {
		p.Ask = &approvalAsk{}
		dec := json.NewDecoder(bytes.NewReader(raw.Ask))
		dec.DisallowUnknownFields()
		err = dec.Decode(p.Ask)
	}
	p.PlanID, p.ProfileID = a.PlanID, a.ProfileID
	switch {
	case err != nil:
		p.Ask = nil
	case p.Ask != nil:
		q := p.Ask
		words, known := approvalButtons[q.Kind]
		if known {
			p.Yes, p.No = words[0], words[1]
		}
		says := q.To != "" || q.Count > 0 || len(q.Companies)+len(q.Details)+len(q.Changes)+len(q.Notes) > 0 || q.Text != ""
		p.Explained = known && q.Title != "" && says && !q.hides()
	default: // a preview without a question, as older versions store it
		p.Yes = "Approve batch"
		p.Explained = p.Note != "" || len(p.Tasks)+len(p.Emails) > 0
	}
	return p
}

func (s *Server) handleAutomation(w http.ResponseWriter, r *http.Request) {
	if s.historyStore == nil {
		http.Error(w, "Database not available", http.StatusInternalServerError)
		return
	}
	pending, err := s.historyStore.PendingBatchApprovals()
	if err != nil {
		http.Error(w, "Unable to load approvals", http.StatusInternalServerError)
		return
	}
	var previews []approvalPreview
	for _, a := range pending {
		previews = append(previews, readApproval(a))
	}
	s.renderWithCSRF(w, r, "automation.html", map[string]interface{}{
		"Title": "Automation approvals", "Previews": previews,
	})
}

// handleAutomationApprove approves or declines one request. No token: browsers can't post this
// cross-site (CrossOriginProtection checks Sec-Fetch-Site).
func (s *Server) handleAutomationApprove(w http.ResponseWriter, r *http.Request) {
	if s.historyStore == nil {
		http.Error(w, "Database not available", http.StatusInternalServerError)
		return
	}
	// a browser form always sends this; curl and scripts don't unless told to
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		http.Error(w, "Approve batches from the Automation page in your browser.", http.StatusForbidden)
		return
	}
	planID := r.FormValue("plan_id")
	switch r.FormValue("decision") {
	case "", "approve":
	case "decline":
		if err := s.historyStore.DeclineBatch(planID); err != nil {
			http.Error(w, "This request is no longer waiting.", http.StatusConflict)
			return
		}
		http.Redirect(w, r, "/automation", http.StatusSeeOther)
		return
	default:
		http.Error(w, "Unknown answer.", http.StatusBadRequest)
		return
	}
	pending, err := s.historyStore.PendingBatchApprovals()
	if err != nil {
		http.Error(w, "Unable to load approvals", http.StatusInternalServerError)
		return
	}
	for _, a := range pending {
		if a.PlanID == planID && !readApproval(a).Explained {
			http.Error(w, "Outis cannot show what this request does, so it cannot be approved.", http.StatusConflict)
			return
		}
	}
	if err := s.historyStore.ApproveBatch(planID, "web"); err != nil {
		http.Error(w, "This batch is no longer waiting for approval. Prepare a new one.", http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/automation", http.StatusSeeOther)
}
