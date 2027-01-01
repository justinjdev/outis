// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
)

func (s *Server) handleAPISendOne(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Rate limiting - prevent abuse of email sending
	if !s.rateLimiter.Allow(rateKey(r, "send")) {
		writeFragment(w, http.StatusTooManyRequests, `<span class="text-warning">Rate limit exceeded. Please wait a moment before sending more emails.</span>`)
		return
	}

	brokerID := chi.URLParam(r, "brokerID")

	br := s.brokerFor(r, brokerID)
	if br == nil {
		writeFragment(w, http.StatusNotFound, `<span class="text-error">Broker not found</span>`)
		return
	}

	// No country check: clicking Send on this broker names it, which the CLI
	// also treats as deliberate (e.g. a past address in another country).

	cfg := s.getConfig()
	if cfg == nil {
		writeFragment(w, http.StatusBadRequest, `<span class="text-error">Email not configured. <a href="/setup" class="underline">Configure now</a></span>`)
		return
	}

	activeProfile := s.activeProfile(r)
	emailCfg := cfg.EmailForProfile(activeProfile)
	if !emailCfg.Configured() {
		writeFragment(w, http.StatusBadRequest, `<span class="text-error">Email not configured. <a href="/setup" class="underline">Configure now</a></span>`)
		return
	}

	if cfg.Options.DryRun {
		writeFragment(w, http.StatusBadRequest, `<span class="text-warning">Web sending is disabled while options.dry_run is true.</span>`)
		return
	}

	if msg := s.sendRefusal(cfg, activeProfile.ID); msg != "" {
		writeFragment(w, http.StatusConflict, `<span class="text-warning" translate="no" lang="en">`+msg+`</span>`)
		return
	}
	if br.Email == "" {
		writeFragment(w, http.StatusBadRequest, `<span class="text-warning">No email on file - needs manual follow-up (check for an opt-out form/portal)</span>`)
		return
	}

	// Held for the send, so a cycle or Send all can't pick this broker too.
	s.cycleMu.Lock()
	release, locked, lockErr := schedule.TryLock(s.dataDir)
	busy := lockErr != nil || !locked || s.cycleRunning || s.jobManager.GetActive(activeProfile.ID) != nil
	s.cycleMu.Unlock()
	if busy {
		if locked {
			release()
		}
		writeFragment(w, http.StatusConflict, `<span class="text-warning">A send is running right now. Try again once it finishes.</span>`)
		return
	}
	defer release()

	refuseUnreadable := func(err error) {
		log.Printf("Error: not sending to %s, because the history can't be read: %v", br.ID, err)
		writeFragment(w, http.StatusConflict, `<span class="text-error" translate="no" lang="en">`+historyUnreadable+`</span>`)
	}

	// Same rules as Send all: exclusions, regions, the resend cooldown, and the
	// letter chosen once.
	letters, err := s.act().FixLetters(activeProfile, []BrokerWithStatus{{Broker: *br}})
	if err != nil {
		refuseUnreadable(err)
		return
	}
	eligible, err := s.act().BrokersFor(activeProfile.ID, brokerQuery{Status: "eligible", Only: []string{br.ID}, AllCountries: true})
	if err != nil {
		refuseUnreadable(err)
		return
	}
	if len(eligible) == 0 {
		writeFragment(w, http.StatusConflict, `<span class="text-warning">Not sent: excluded, outside your regions, or still inside the wait after its last request.</span>`)
		return
	}
	if s.historyStore != nil {
		limit := effectiveDailyLimit(cfg)
		n, err := s.historyStore.CountSentSinceProfiles(cfg.MailboxProfileIDs(activeProfile), time.Now().Add(-24*time.Hour))
		if err != nil {
			refuseUnreadable(err)
			return
		}
		if n >= limit {
			writeFragment(w, http.StatusConflict, fmt.Sprintf(`<span class="text-warning">Daily limit of %d emails reached. Try again later.</span>`, limit))
			return
		}
	}

	why, err := letters.LeftOut(cfg, *br)
	if err != nil {
		refuseUnreadable(err)
		return
	}
	if why != "" {
		writeFragment(w, http.StatusConflict, `<span class="text-warning" translate="no" lang="en">Not sent. `+template.HTMLEscapeString(why)+`</span>`)
		return
	}

	sender := email.NewSMTPSender(emailCfg.SMTP, emailCfg.From)

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	record, err := email.SendRemoval(ctx, sender, s.tmplEngine, letters.For(*br), activeProfile, emailCfg.From, *br)
	if errors.Is(err, email.ErrNotStarted) {
		writeFragment(w, http.StatusConflict, `<span class="text-warning">Not sent: `+template.HTMLEscapeString(strings.TrimPrefix(err.Error(), "not sent: "))+`</span>`)
		return
	}
	if err != nil {
		_, _ = fmt.Fprintf(w, `<span class="text-error">Template error: %s</span>`, template.HTMLEscapeString(err.Error()))
		return
	}
	if err := s.recordSend(record); err != nil {
		// 409, not 5xx: htmx only swaps 4xx here, and an unseen message invites a second click
		msg := "The email was sent but could not be saved to history. Do not send it again."
		if record.Status == history.StatusUnconfirmed {
			msg = maybeSentNotRecordedMsg
		}
		writeFragment(w, http.StatusConflict, `<span class="text-error">`+msg+`</span>`)
		return
	}

	switch record.Status {
	case history.StatusSent:
		_, _ = w.Write([]byte(`<span class="badge badge-success">Sent</span>`))
	case history.StatusUnconfirmed:
		_, _ = fmt.Fprintf(w, `<span class="badge badge-warning" title="%s">May have been sent</span>`, template.HTMLEscapeString(record.Error))
	default:
		_, _ = fmt.Fprintf(w, `<span class="text-error" title="%s">Failed</span>`, template.HTMLEscapeString(record.Error))
	}
	// a broker that was just emailed loses its Send button
	if row, ok := s.brokerRow(activeProfile.ID, br.ID); ok {
		s.renderPartial(w, "partials/broker-actions-oob.html", row)
	}
}

// recordSend stores a send attempt, retrying a few times. A lost record means
// the broker is emailed again, so the caller must stop on the error. Only for
// callers that do not retry themselves (email.Batch does).
func (s *Server) recordSend(record *history.Record) error {
	if s.historyStore == nil {
		return nil
	}
	var err error
	for i := range 3 {
		if err = s.historyStore.Add(record); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 100 * time.Millisecond)
	}
	log.Printf("Error: failed to record send to %s in history: %v", record.BrokerID, err)
	return err
}

func splitBrokerIDs(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '\n' || r == ' ' || r == '\t'
	})
}

func (s *Server) handleAPISendAll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	// Rate limiting - prevent abuse of bulk email sending
	if !s.rateLimiter.Allow(rateKey(r, "send-all")) {
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Rate limit exceeded. Please wait before sending another batch."})
		return
	}

	activeProfile := s.activeProfile(r)

	if activeJob := s.jobManager.GetActive(activeProfile.ID); activeJob != nil {
		busy := "A send job is already in progress"
		activeJob.Locked(func() {
			if activeJob.Stopping {
				busy = stillFinishing
			}
		})
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":  busy,
			"job_id": activeJob.ID,
		})
		return
	}

	cfg := s.getConfig()
	if cfg == nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Email not configured. Please configure email settings first."})
		return
	}
	emailCfg := cfg.EmailForProfile(activeProfile)
	if !emailCfg.Configured() {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Email not configured. Please configure email settings first."})
		return
	}
	if cfg.Options.DryRun {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Web sending is disabled while options.dry_run is true."})
		return
	}

	if msg := s.sendRefusal(cfg, activeProfile.ID); msg != "" {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}

	limitFormBody(w, r)
	toSend, errMsg := s.sendSelection(r, activeProfile.ID)
	if errMsg != "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": errMsg})
		return
	}

	job, err := s.startSelection(activeProfile, toSend, r.FormValue("ignore_daily_limit") == "true", func() ([]BrokerWithStatus, string) {
		return s.sendSelection(r, activeProfile.ID)
	})
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"job_id": job.ID,
		"total":  job.Total,
	})
}

const stillFinishing = "The previous send is still finishing, try again in a few seconds."

// startSend runs start, an Env method that takes the mail lock and starts a
// job. cycleMu is held throughout, so the in-app scheduler can't start a cycle
// between the lock and the job.
func (s *Server) startSend(start func(*actions.Env) (*Job, error)) (*Job, error) {
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	e := s.act()
	e.Busy = s.sendingLocked // cycleMu is already held
	e.Reload = s.reloadForSend
	job, err := start(e)
	var r actions.Refusal
	if !errors.As(err, &r) {
		return job, err
	}
	log.Printf("Nothing sent: %v", err)
	if r.Kind == actions.Busy {
		switch {
		case s.cycleRunning:
			r.Text = "An automatic run is sending right now. Try again once it finishes."
		case s.jobManager.AnyActive() && !s.jobManager.AnyStopping(): // maybe one Claude started
			r.Text = "A send is running already. Try again once it finishes."
		case s.jobManager.AnyActive():
			r.Text = stillFinishing
		default: // the lock doesn't say whose it is
			r.Text = "Another send is running outside this page, for example an automatic run. Try again once it finishes."
		}
	}
	return nil, r
}

// reloadForSend is Env.Reload. refreshConfig keeps the old settings when the
// file can't be read, which will do for a page but not for sending on.
func (s *Server) reloadForSend() (*config.Config, error) {
	s.refreshConfig() // another process may have saved it
	if s.configPath == "" {
		return s.getConfig(), nil
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	if fileStamp(s.configPath) == "" || strings.HasPrefix(s.cfgStamp, "failed ") {
		return nil, errors.New("the config file can't be read")
	}
	return s.getConfig(), nil
}

// startSelection sends to who pick finds once the mail lock is held. was is
// what it found before: when another send got in between, nothing goes out.
func (s *Server) startSelection(p config.NamedProfile, was []BrokerWithStatus, ignoreLimit bool, pick func() ([]BrokerWithStatus, string)) (*Job, error) {
	same := func(a, b BrokerWithStatus) bool { return a.ID == b.ID && a.Email == b.Email }
	return s.startSend(func(e *actions.Env) (*Job, error) {
		return e.StartJob(p, func() ([]BrokerWithStatus, error) {
			now, msg := pick()
			if msg == historyUnreadable {
				return nil, actions.Refusal{Kind: actions.Blocked, Text: msg}
			}
			if !slices.EqualFunc(was, now, same) {
				return nil, actions.Refusal{Kind: actions.Changed, Text: "Nothing was sent. Who is due changed in the meantime. Check the list and send again."}
			}
			return now, nil
		}, ignoreLimit, s.jobManager)
	})
}

// bulkQuery reads the filters shared by Send to all, its preview and bulk Mark
// sent from the form. An empty status becomes defaultStatus. The message is
// non-empty when the request names an unknown status or broker.
func (s *Server) bulkQuery(r *http.Request, defaultStatus string) (brokerQuery, string) {
	status := strings.ToLower(strings.TrimSpace(r.FormValue("status")))
	if status == "" {
		status = defaultStatus
	}
	if !history.IsSendFilter(status) {
		return brokerQuery{}, "Status must be eligible, never, failed, or all."
	}
	only := splitBrokerIDs(r.FormValue("broker_ids"))
	if unknown := s.brokers().UnknownIDs(only); len(unknown) > 0 {
		return brokerQuery{}, "Unknown broker IDs: " + strings.Join(unknown, ", ")
	}
	return brokerQuery{
		Search: r.FormValue("search"), Category: r.FormValue("category"), Region: r.FormValue("region"), Status: status,
		Only: only, Skip: splitBrokerIDs(r.FormValue("exclude_ids")),
	}, ""
}

// sendSelection is who Send to all would mail, in send order. Bulk send never
// targets missing-email or excluded brokers: there's nowhere to send, and
// exclusion means "don't send to this one". all_countries is ignored, like the CLI.
func (s *Server) sendSelection(r *http.Request, profileID string) ([]BrokerWithStatus, string) {
	q, errMsg := s.bulkQuery(r, "eligible")
	if errMsg != "" {
		return nil, errMsg
	}
	rows, err := s.act().BrokersFor(profileID, q)
	if err != nil {
		log.Printf("Error: not sending, because the history can't be read: %v", err)
		return nil, historyUnreadable
	}
	toSend := slices.DeleteFunc(rows, func(b BrokerWithStatus) bool { return strings.TrimSpace(b.Email) == "" })
	history.SortBySendPriority(toSend, func(b BrokerWithStatus) time.Time { return b.LastSentAt })

	if len(toSend) == 0 {
		switch q.Status {
		case "eligible":
			return nil, "No pending brokers to send to."
		case "failed":
			return nil, "No failed brokers to retry."
		}
		return nil, fmt.Sprintf("No brokers matching status %q to send to.", q.Status)
	}
	return toSend, ""
}

const sendPreviewRows = 10

// handleAPISendPreview is `send --dry-run`: what Send to all would mail right
// now. It sends nothing and writes no history.
func (s *Server) handleAPISendPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	cfg := s.getConfig()
	if cfg == nil {
		fail(http.StatusBadRequest, "Email not configured. Please configure email settings first.")
		return
	}
	limitFormBody(w, r)
	active := s.activeProfile(r)
	toSend, errMsg := s.sendSelection(r, active.ID)
	if errMsg != "" {
		fail(http.StatusBadRequest, errMsg)
		return
	}

	limit := effectiveDailyLimit(cfg)
	today := 0
	if s.historyStore != nil {
		today, _ = s.historyStore.CountSentSinceProfiles(cfg.MailboxProfileIDs(active), time.Now().Add(-24*time.Hour))
	}
	now := len(toSend)
	ignore := r.FormValue("ignore_daily_limit") == "true"
	if !ignore {
		now = min(now, max(limit-today, 0))
	}

	type row struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Email   string `json:"email"`
		Subject string `json:"subject"`
	}
	rows := make([]row, 0, sendPreviewRows)
	for _, b := range toSend[:min(now, sendPreviewRows)] {
		rw := row{ID: b.ID, Name: b.Name, Email: b.Email}
		if e, err := s.letterFor(active, b.Broker).Render(s.tmplEngine, active.Profile, b.Broker); err == nil {
			rw.Subject = e.Subject
		} else {
			rw.Subject = "(template error: " + err.Error() + ")"
		}
		rows = append(rows, rw)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"total": len(toSend), "send_now": now, "daily_limit": limit, "sent_today": today,
		"ignore_daily_limit": ignore, "brokers": rows,
	})
}

func effectiveDailyLimit(cfg *config.Config) int { return actions.EffectiveDailyLimit(cfg) }

func (s *Server) handleAPIJobActive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	job := s.jobManager.GetActive(s.activeProfile(r).ID)
	if job == nil {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"job": nil})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"job": job})
}

func (s *Server) handleAPIJobStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	jobID := chi.URLParam(r, "jobID")
	job := s.jobManager.Get(jobID)
	if job != nil && job.ProfileID != s.activeProfile(r).ID {
		job = nil
	}

	if job == nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "job not found"})
		return
	}

	_ = json.NewEncoder(w).Encode(job)
}

// handleAPIJobCancel cancels a running job
func (s *Server) handleAPIJobCancel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	jobID := chi.URLParam(r, "jobID")
	job := s.jobManager.Get(jobID)
	if job != nil && job.ProfileID != s.activeProfile(r).ID {
		job = nil
	}

	if job == nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "job not found"})
		return
	}

	job.Cancel()
	status := "cancelled"
	job.Locked(func() {
		if job.Stopping {
			status = "stopping"
		}
	})
	_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
}
