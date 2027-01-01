// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

// Another process (outis mcp, say) wrote to a company between Send all reading
// the list and getting the mail lock.
func TestSendAllChecksAgainUnderTheLock(t *testing.T) {
	relay := smtptest.Start(t)
	s := sendServer(t, relay)
	p, err := s.getConfig().GetProfile("default")
	if err != nil {
		t.Fatal(err)
	}
	r := loopbackRequest(http.MethodPost, "/api/send-all", nil)
	pick := func() ([]BrokerWithStatus, string) { return s.sendSelection(r, "default") }
	was, msg := pick()
	if msg != "" || len(was) < 2 {
		t.Fatalf("%d to send, %q", len(was), msg)
	}
	if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: was[0].ID, Email: was[0].Email, Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_, err = s.startSelection(p, was, false, pick)
	var refused actions.Refusal
	if !errors.As(err, &refused) || refused.Kind != actions.Changed || len(relay.Recipients()) != 0 {
		t.Fatalf("a stale list: %v, wrote to %v", err, relay.Recipients())
	}
	now, _ := pick()
	job, err := s.startSelection(p, now, false, pick)
	if err != nil {
		t.Fatalf("the list as it is now: %v", err)
	}
	waitForJob(t, job)
	if got := relay.Recipients(); len(got) != len(now) || job.Total != len(now) {
		t.Errorf("wrote to %v, want %d", got, len(now))
	}
}

func TestSendsWaitForAnotherProcess(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	setOptions(s, func(c *config.Config) { c.Options.NoticesSeen = []string{sendGateID("default")} })
	page := getLetters(t, s)
	release, ok, err := schedule.TryLock(s.dataDir)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	const busy = "The previous send is still finishing, try again in a few seconds."
	if rec := approve(t, s, page, broker.OperatorIDs[0]); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Nothing new was sent. "+busy) {
		t.Errorf("letters: %d", rec.Code)
	}
	if rec := post(t, s, "/api/send-all", url.Values{"broker_ids": {"spokeo"}}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), busy) {
		t.Errorf("send all: %d %s", rec.Code, rec.Body.String())
	}
	release()
	sent := sentJob(t, s, approve(t, s, page, broker.OperatorIDs[0]))
	waitForJob(t, sent)
	if got := relay.Recipients(); len(got) != 1 {
		t.Errorf("wrote to %v", got)
	}
}

// The page must not offer a letter that StartSend refuses.
func TestLettersLeaveOutACompanyWhoseReplyIsHandled(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	held := broker.OperatorIDs[0]
	req := &history.Record{ProfileID: "default", BrokerID: held, BrokerName: held, Email: "privacy@" + held + ".example", Template: "tdpsa", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -40)}
	if err := s.historyStore.Add(req); err != nil {
		t.Fatal(err)
	}
	tick := `value="` + held + `" checked`
	if !strings.Contains(getLetters(t, s), tick) {
		t.Fatal("a silent company is due again after 40 days")
	}
	reply := &history.BrokerResponse{ProfileID: "default", BrokerID: held, BrokerName: held, EmailSubject: "Your request", EmailBody: "Hello.", ReceivedAt: time.Now().AddDate(0, 0, -2)}
	if err := errors.Join(
		s.historyStore.AddBrokerResponse(reply),
		s.historyStore.SaveAIReview(&history.AIReview{ResponseID: reply.ID, ProfileID: "default", BrokerID: held, RequestID: req.ID, Action: "wait", State: history.AISent}),
		s.historyStore.ClaimAIReply("default", held, fmt.Sprintf("draft:%d", reply.ID)),
	); err != nil {
		t.Fatal(err)
	}
	page := getLetters(t, s)
	if strings.Contains(page, tick) {
		t.Error("the page offers the letter again")
	}
	if rec := approve(t, s, page, held); rec.Code != http.StatusConflict {
		t.Errorf("sent anyway: %d", rec.Code)
	}
	waitForJob(t, sentJob(t, s, approve(t, s, page, broker.OperatorIDs[1])))
	if got := relay.Recipients(); len(got) != 1 {
		t.Errorf("wrote to %v", got)
	}
}
