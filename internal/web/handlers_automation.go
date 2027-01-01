// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/justinjdev/outis/internal/history"
)

// approvalPreview is a stored request as the approver sees it. Every key it can
// have is here and on the page: one that isn't makes it unapprovable.
type approvalPreview struct {
	PlanID        string            `json:"-"`
	Explained     bool              `json:"-"` // false: shown without an Approve button
	Yes, No       string            `json:"-"`
	Ask           *approvalAsk      `json:"ask"`
	BatchID       string            `json:"batch_id"`
	Hidden        int               `json:"hidden"` // characters left out of names in Ask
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

// approvalAsk is the question internal/mcpserver puts to the person (its type ask).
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

func (q approvalAsk) facts() history.AskFacts {
	f := history.AskFacts{"title": {q.Title}, "to": {q.To}, "from": {q.From}, "text": {q.Text}, "companies": q.Companies, "details": q.Details, "notes": q.Notes}
	if q.Count > 0 {
		f["count"] = []string{strconv.Itoa(q.Count)}
	}
	for _, c := range q.Changes {
		f["changes"] = append(f["changes"], c.Name)
	}
	return f
}

// hides reports a character the page would not show, so the person would
// approve something other than what they read.
func (p approvalPreview) hides() bool {
	all := []string{p.Note, p.BatchID}
	for k, v := range p.ProfileFields {
		all = append(all, k, v)
	}
	for _, t := range p.Tasks {
		all = append(all, t.BrokerName, t.Kind, t.URL)
	}
	for _, m := range p.Emails {
		all = append(all, m.To, m.From, m.Subject, m.Body)
	}
	if q := p.Ask; q != nil {
		all = slices.Concat(all, []string{q.Title, q.To, q.From, q.Text}, q.Companies, q.Details, q.Notes)
		for _, c := range q.Changes {
			all = append(all, c.Name, c.Before, c.After)
		}
	}
	return slices.ContainsFunc(all, history.HasHidden)
}

// readApproval never drops a row: one it can't explain can still be declined.
func readApproval(a history.BatchApproval) approvalPreview {
	var p approvalPreview
	dec := json.NewDecoder(strings.NewReader(a.Preview))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || dec.More() {
		return approvalPreview{PlanID: a.PlanID, ProfileID: a.ProfileID, No: "Don't allow"}
	}
	p.PlanID, p.ProfileID = a.PlanID, a.ProfileID
	p.Yes, p.No = "Approve batch", "Don't allow"
	if p.Ask == nil { // as older versions store it
		p.Explained = (p.Note != "" || len(p.Tasks)+len(p.Emails) > 0) && !p.hides()
		return p
	}
	if kind, ok := history.AskKinds[p.Ask.Kind]; ok {
		p.Yes, p.No = kind.Yes, kind.No
	}
	p.Explained = p.Ask.facts().Explains(p.Ask.Kind) && !p.hides()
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
