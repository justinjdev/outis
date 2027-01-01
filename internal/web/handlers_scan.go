// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/inbox"
	"github.com/justinjdev/outis/internal/reclassify"
)

func (s *Server) handleAPIResponses(w http.ResponseWriter, r *http.Request) {
	if s.historyStore == nil {
		http.Error(w, "Unable to load responses", http.StatusInternalServerError)
		return
	}
	f := readPipelineFilter(r)
	responses, total, err := s.historyStore.QueryBrokerResponses(s.activeProfile(r).ID, history.ResponseQuery{
		Type: r.URL.Query().Get("type"), NeedsReview: r.URL.Query().Get("needs_review") == "true", Search: f.Search, Limit: pipelinePageSize, Offset: (f.Page - 1) * pipelinePageSize,
	})
	if err != nil {
		http.Error(w, "Unable to load responses", http.StatusInternalServerError)
		return
	}
	s.renderPartial(w, "partials/response-list.html", map[string]interface{}{
		"Responses": responses, "Search": f.Search, "Total": total,
		"Filtered": f.Search != "" || r.URL.Query().Get("type") != "" || r.URL.Query().Get("needs_review") == "true",
	})
}

func (s *Server) handleAPIResponseReviewed(w http.ResponseWriter, r *http.Request) {
	var responseID int64
	if _, err := fmt.Sscanf(chi.URLParam(r, "responseID"), "%d", &responseID); err != nil {
		http.Error(w, "Response not found", http.StatusNotFound)
		return
	}
	if s.historyStore == nil {
		http.Error(w, "Database not available", http.StatusInternalServerError)
		return
	}
	if err := s.historyStore.MarkBrokerResponseReviewed(responseID, s.activeProfile(r).ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Response not found", http.StatusNotFound)
		} else {
			http.Error(w, "Could not mark the reply reviewed: "+err.Error(), http.StatusInternalServerError)
		}
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		tasksChanged(w)
		return
	}
	http.Redirect(w, r, "/tasks", http.StatusFound)
}

// handleAPIResponseType is a person setting a reply's type from the review page.
func (s *Server) handleAPIResponseType(w http.ResponseWriter, r *http.Request) {
	var responseID int64
	if _, err := fmt.Sscanf(chi.URLParam(r, "responseID"), "%d", &responseID); err != nil {
		http.Error(w, "Response not found", http.StatusNotFound)
		return
	}
	if s.historyStore == nil {
		http.Error(w, "Database not available", http.StatusInternalServerError)
		return
	}
	switch err := s.act().SortReply(s.activeProfile(r), responseID, r.FormValue("type")); {
	case errors.Is(err, actions.ErrNoReply):
		http.Error(w, "Response not found", http.StatusNotFound)
		return
	case errors.Is(err, history.ErrBadReplyType):
		http.Error(w, "Choose one of the listed reply types", http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "Could not set the reply type: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		tasksChanged(w)
		return
	}
	http.Redirect(w, r, "/tasks", http.StatusFound)
}

const maxScanDays = 365

// formDays reads the optional "days" field (`monitor --days`, `bounces clear
// --days`): empty means def, anything outside 1..365 is refused with an alert.
func formDays(w http.ResponseWriter, r *http.Request, def int) (int, bool) {
	limitFormBody(w, r)
	v := strings.TrimSpace(r.FormValue("days"))
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxScanDays {
		writeScanAlert(w, "error", fmt.Sprintf("Days must be a whole number from 1 to %d.", maxScanDays), "")
		return 0, false
	}
	return n, true
}

func (s *Server) handleAPIInboxScan(w http.ResponseWriter, r *http.Request) {
	days, ok := formDays(w, r, 7)
	if !ok {
		return
	}
	s.scanInbox(w, r, inbox.ScanOptions{Days: days, IncludeArchive: true}, 60*time.Second)
}

// handleAPIInboxRescan re-reads 30 days (or "days") and reclassifies replies already stored.
func (s *Server) handleAPIInboxRescan(w http.ResponseWriter, r *http.Request) {
	days, ok := formDays(w, r, 30)
	if !ok {
		return
	}
	s.scanInbox(w, r, inbox.ScanOptions{Days: days, IncludeArchive: true, Reclassify: true}, 180*time.Second)
}

func (s *Server) inboxConfigured(r *http.Request) bool {
	return s.act().HasInbox(s.activeProfile(r))
}

// scanInbox scans the active profile's own inbox (its mail.inbox override,
// or the shared inbox: block) - automatic cycles cover
// every configured inbox.
func (s *Server) scanInbox(w http.ResponseWriter, r *http.Request, opt inbox.ScanOptions, timeout time.Duration) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if !s.inboxConfigured(r) {
		_, _ = w.Write([]byte(`<div class="alert alert-warning"><strong>Inbox monitoring not configured.</strong>
			Go to <a href="/settings" class="underline">Settings</a> to configure IMAP access.</div>`))
		return
	}
	if s.historyStore == nil {
		writeScanAlert(w, "error", "Database not available.", "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	res, err := s.act().Scan(ctx, s.activeProfile(r), opt)
	if err != nil {
		writeInboxError(w, "Failed to fetch emails:", err)
		return
	}
	s.readReplies(w, r) // first: it may find that a reply asks for the form
	s.sendFormReplies(w, r)
	if res.Summary.Total == 0 && res.AccountReplies > 0 {
		writeScanAlert(w, "success", fmt.Sprintf("%d new reply(ies) to your account deletion emails.", res.AccountReplies), "See them under Accounts, My accounts.")
		return
	}
	if res.Summary.Total == 0 {
		writeScanAlert(w, "info", "No broker emails found.", fmt.Sprintf("No emails from known data brokers in the last %d days.", opt.Days))
		return
	}

	sum := res.Summary
	updated := ""
	if opt.Reclassify {
		updated = fmt.Sprintf(`<div>Updated: <span class="font-semibold">%d</span></div>`, res.Updated)
	}
	_, _ = fmt.Fprintf(w, `
		<div class="alert alert-success">
			<strong>Scan complete!</strong> Found %d broker emails.
			<div class="mt-2 text-sm grid grid-cols-2 gap-2">
				<div>New: <span class="font-semibold">%d</span></div>
				%s
			</div>
			<div class="mt-2 text-sm grid grid-cols-3 gap-2">
				<div>Success: <span class="font-semibold">%d</span></div>
				<div>Form required: <span class="font-semibold">%d</span></div>
				<div>Confirm required: <span class="font-semibold">%d</span></div>
				<div>Pending: <span class="font-semibold">%d</span></div>
				<div>Rejected: <span class="font-semibold">%d</span></div>
				<div>No data held: <span class="font-semibold">%d</span></div>
				<div>Unknown: <span class="font-semibold">%d</span></div>
			</div>
			<p class="mt-2 text-sm">
				<a href="/tasks" class="underline font-medium">View action items</a> |
				<a href="/pipeline" class="underline">Refresh page</a>
			</p>
		</div>
	`, sum.Total, len(res.New), updated, sum.Success, sum.FormRequired, sum.ConfirmRequired, sum.Pending, sum.Rejected, sum.NoData, sum.Unknown)
}

// writeInboxError says that the mailbox could not be opened, or else what failed.
func writeInboxError(w http.ResponseWriter, failed string, err error) {
	if _, ok := errors.AsType[actions.InboxError](err); ok {
		failed = "Failed to connect to inbox:"
	}
	if errors.Is(err, inbox.ErrNotStored) {
		failed = `<span translate="no" lang="en">The mailbox was read, but not everything was kept:</span>`
	}
	writeScanAlert(w, "error", failed, err.Error())
}

// writeScanAlert writes an .alert-<kind> banner (layout.html); detail is escaped.
func writeScanAlert(w http.ResponseWriter, kind, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<div class="alert alert-%s"><strong>%s</strong> %s</div>`, kind, title, template.HTMLEscapeString(detail))
}

// handleAPIReclassify reclassifies all saved replies (shared with
// the Reclassify button).
func (s *Server) handleAPIReclassify(w http.ResponseWriter, r *http.Request) {
	if s.historyStore == nil {
		writeScanAlert(w, "error", "Database not available.", "")
		return
	}
	var inboxes []config.InboxConfig
	if cfg := s.getConfig(); cfg != nil {
		inboxes = cfg.ConfiguredInboxes()
	}
	var brokers []broker.Broker
	if db := s.brokers(); db != nil {
		brokers = db.Brokers
	}
	sum, err := reclassify.Run(r.Context(), s.historyStore, inboxes, brokers)
	if err != nil {
		writeScanAlert(w, "error", "Reclassification failed:", err.Error())
		return
	}
	if sum.Total == 0 {
		writeScanAlert(w, "info", "No responses to reclassify.", "")
		return
	}

	_, _ = fmt.Fprintf(w, `
		<div class="alert alert-success">
			<strong>Reclassification complete!</strong> Processed %d records.
			<div class="mt-2 text-sm grid grid-cols-2 gap-2">
				<div>Updated: <span class="font-semibold">%d</span></div>
				<div>Unchanged: <span class="font-semibold">%d</span></div>
			</div>
			<div class="mt-2 text-sm grid grid-cols-3 gap-2">
				<div>Pending: <span class="font-semibold">%d</span></div>
				<div>Rejected: <span class="font-semibold">%d</span></div>
				<div>No data held: <span class="font-semibold">%d</span></div>
				<div>Success: <span class="font-semibold">%d</span></div>
				<div>Form required: <span class="font-semibold">%d</span></div>
				<div>Confirm required: <span class="font-semibold">%d</span></div>
				<div>Unknown: <span class="font-semibold">%d</span></div>
			</div>
			<p class="mt-2 text-sm">
				<a href="/tasks" class="underline font-medium">View action items</a> |
				<a href="/pipeline" class="underline">Refresh page</a>
			</p>
		</div>
	`, sum.Total, sum.Updated, sum.Unchanged, sum.Pending, sum.Rejected, sum.NoData, sum.Success, sum.FormRequired, sum.ConfirmRequired, sum.Unknown)
}
