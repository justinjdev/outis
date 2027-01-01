// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

const sendRunning = "A send is running right now. Try again once it finishes."

func holdCycleLock(t *testing.T, s *Server) (release func()) {
	t.Helper()
	release, ok, err := schedule.TryLock(s.dataDir)
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	return release
}

func TestAdIDReplyWaitsForARunningSend(t *testing.T) {
	s, relay, r := adidSendServer(t)
	target := fmt.Sprintf("/pipeline/responses/%d/reply-adid", r.ID)
	release := holdCycleLock(t, s)
	rec := post(t, s, target, url.Values{"label": {"phone"}})
	release()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), sendRunning) || len(relay.Recipients()) != 0 {
		t.Fatalf("during a send: %d, recipients %v", rec.Code, relay.Recipients())
	}
	if rec := post(t, s, target, url.Values{"label": {"phone"}}); rec.Code != http.StatusSeeOther || len(relay.Recipients()) != 1 {
		t.Errorf("after the send: %d, recipients %v", rec.Code, relay.Recipients())
	}
	holdCycleLock(t, s)() // the reply let go of it
}

func TestAccountMailWaitsForARunningSend(t *testing.T) {
	relay := smtptest.Start(t)
	s := sendServer(t, relay)
	cfg := *s.getConfig()
	cfg.Social.Email = true
	s.config.Store(&cfg)
	if err := s.historyStore.SetAccountMark("default", "kick", "have"); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"action": {"send"}, "subject": {"Delete me"}, "body": {"Please delete jane99"}}
	release := holdCycleLock(t, s)
	rec := accountMailReq(s, s.handleAccountEmailSend, http.MethodPost, "kick", form)
	release()
	if body := rec.Body.String(); !strings.Contains(body, sendRunning) || !strings.Contains(body, "Please delete jane99") || len(relay.Recipients()) != 0 {
		t.Fatalf("during a send: %d, recipients %v", rec.Code, relay.Recipients())
	}
	if rec := accountMailReq(s, s.handleAccountEmailSend, http.MethodPost, "kick", form); rec.Code != http.StatusSeeOther || len(relay.Recipients()) != 1 {
		t.Errorf("after the send: %d, recipients %v", rec.Code, relay.Recipients())
	}
	holdCycleLock(t, s)()
}

func TestSendOneRefusesAStartedLetter(t *testing.T) {
	relay := smtptest.Start(t)
	s := sendServer(t, relay)
	if err := s.historyStore.StartSend(&history.Record{ProfileID: "default", BrokerID: "spokeo", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rec := post(t, s, "/api/send/spokeo", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Not sent: this letter may already have gone out") || len(relay.Recipients()) != 0 {
		t.Errorf("%d %s, recipients %v", rec.Code, rec.Body.String(), relay.Recipients())
	}
}

func TestUnwritableJournalStopsSendingAndSaysWhy(t *testing.T) {
	relay := smtptest.Start(t)
	s := sendServer(t, relay)
	dir := t.TempDir()
	store, err := history.NewStore(filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s.historyStore = store
	if err := os.Mkdir(filepath.Join(dir, "unrecorded-sends.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := post(t, s, "/api/send/spokeo", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "could not note the letter before sending it") {
		t.Errorf("one: %d %s", rec.Code, rec.Body.String())
	}
	rec = post(t, s, "/api/send-all", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("all: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for s.jobManager.GetActive("default") != nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	job := s.jobManager.Get(body.JobID)
	if job == nil || !strings.Contains(job.Error, "could not note the letter before sending it") || job.Failed != 1 {
		t.Errorf("job = %+v; want it stopped at the first letter, with the reason", job)
	}
	if len(relay.Recipients()) != 0 {
		t.Errorf("sent without a note: %v", relay.Recipients())
	}
}

func TestSettingsShowWhyTheLastCycleStopped(t *testing.T) {
	s := smokeServer(t)
	const why = "stopped with 0 sent: not sent: could not note the letter before sending it"
	if err := schedule.SaveState(s.dataDir, schedule.State{LastRun: time.Now(), Mode: "os", Error: why}); err != nil {
		t.Fatal(err)
	}
	if body := do(t, s, http.MethodGet, "/settings", false).Body.String(); !strings.Contains(body, why) {
		t.Error("Settings does not show the saved error")
	}
}
