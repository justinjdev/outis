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
	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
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
	const busy = "Another send is running outside this page, for example an automatic run. Try again once it finishes."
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

// A stopped send counts as running until its last letter is recorded.
func TestStoppedSendIsStillFinishing(t *testing.T) {
	relay := smtptest.Start(t)
	held := relay.Hold(t)
	s := lettersServer(t, relay)
	setOptions(s, func(c *config.Config) {
		c.Email.SMTP.Port = held.Port
		c.Options.NoticesSeen = []string{sendGateID("default")}
	})
	page := getLetters(t, s)
	rec := approve(t, s, page, broker.OperatorIDs[:2]...)
	job := sentJob(t, s, rec)
	for held.Connections.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if got := post(t, s, "/api/job/"+job.ID+"/cancel", nil); !strings.Contains(got.Body.String(), "stopping") {
		t.Errorf("cancel: %s", got.Body.String())
	}
	if got := do(t, s, http.MethodGet, "/api/job/"+job.ID+"/status", false).Body.String(); !strings.Contains(got, `"status":"running"`) || !strings.Contains(got, `"stopping":true`) {
		t.Errorf("status: %s", got)
	}
	if !strings.Contains(getLetters(t, s), `id="letters-running"`) {
		t.Error("the page already shows a result")
	}
	for path, form := range map[string]url.Values{"/api/send-all": {"broker_ids": {"spokeo"}}, "/letters": {"shown": {shownValue.FindStringSubmatch(page)[1]}, "broker": {broker.OperatorIDs[2]}}} {
		if got := post(t, s, path, form); got.Code != http.StatusConflict || path == "/api/send-all" && !strings.Contains(got.Body.String(), stillFinishing) {
			t.Errorf("%s meanwhile: %d %s", path, got.Code, got.Body.String()[:min(200, got.Body.Len())])
		}
	}
	held.Release()
	waitForJob(t, job)
	if got := do(t, s, http.MethodGet, rec.Header().Get("Location"), false).Body.String(); !strings.Contains(got, "Stopped. 1 letter sent.") {
		t.Error("the page miscounts the letter in hand")
	}
}

// The scheduler must not get in between the lock and the job.
func TestStartSendKeepsTheSchedulerOut(t *testing.T) {
	s := sendServer(t, smtptest.Start(t))
	_, _ = s.startSend(func(*actions.Env) (*Job, error) {
		if s.cycleMu.TryLock() {
			s.cycleMu.Unlock()
			t.Error("a cycle could start now")
		}
		return nil, actions.Refusal{Kind: actions.Invalid, Text: "made-up"}
	})
}

// Settings changed on the page during a send count from the next letter on.
func TestWebSendReadsTheSettingsAgain(t *testing.T) {
	relay := smtptest.Start(t)
	held := relay.Hold(t)
	s := lettersServer(t, relay)
	setOptions(s, func(c *config.Config) { c.Email.SMTP.Port = held.Port })
	job := sentJob(t, s, approve(t, s, getLetters(t, s), broker.OperatorIDs[:3]...))
	for held.Connections.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	setOptions(s, func(c *config.Config) { c.Options.ExcludedBrokers = []string{broker.OperatorIDs[1]} })
	held.Release()
	waitForJob(t, job)
	if n := len(relay.Data()); n != 2 {
		t.Errorf("%d letters out, want 2", n)
	}
	page := do(t, s, http.MethodGet, "/letters?job="+job.ID, false).Body.String()
	if want := "Not written to: " + broker.OperatorIDs[1] + " Inc. It was excluded in Settings meanwhile."; !strings.Contains(page, want) {
		t.Errorf("the page lacks %q", want)
	}
}

func TestLettersPageLeavesOutAnInterruptedLetter(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	id := broker.OperatorIDs[0]
	if err := s.historyStore.StartSend(&history.Record{ProfileID: "default", BrokerID: id, Email: "privacy@" + id + ".example", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if page := getLetters(t, s); strings.Contains(page, `value="`+id+`" checked`) || !strings.Contains(page, actions.MayHaveGone) {
		t.Error("the page offers a letter that may have gone, or doesn't say so")
	}
}

// Seen in the browser: a normal send told the person to check their Sent folder.
func TestLettersPageDuringASend(t *testing.T) {
	s, _, held, job := sendingLetters(t, func(*config.Config) {})
	page := getLetters(t, s)
	if strings.Contains(page, actions.MayHaveGone) || !strings.Contains(page, "The letter is being sent now.") {
		t.Error("the page takes the letter in hand for an interrupted one")
	}
	held.Release()
	waitForJob(t, job)
}

func TestLettersPageNamesInterruptedBrokers(t *testing.T) {
	s := allBrokersServer(t)
	if err := s.historyStore.StartSend(&history.Record{ProfileID: "default", BrokerID: "acme", Email: "privacy@acme.example", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if page := getLetters(t, s); !strings.Contains(page, "Left out for now: Acme Ads. The letter may") || !strings.Contains(page, ">Start writing to 2</button>") {
		t.Error("the page counts an interrupted company, or doesn't name it")
	}
}

// The Send button of one company keeps to the same rules as a list.
func TestSendOneLeavesOutACompanyThatAnswered(t *testing.T) {
	relay := smtptest.Start(t)
	s := sendServer(t, relay)
	req := &history.Record{ProfileID: "default", BrokerID: "spokeo", BrokerName: "Spokeo", Email: "privacy@spokeo.com", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -45)}
	reply := &history.BrokerResponse{ProfileID: "default", BrokerID: "spokeo", BrokerName: "Spokeo", EmailSubject: "Your request", EmailBody: "Hello.", ReceivedAt: time.Now().AddDate(0, 0, -2)}
	if err := errors.Join(s.historyStore.Add(req), s.historyStore.AddBrokerResponse(reply)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		s.historyStore.SaveAIReview(&history.AIReview{ResponseID: reply.ID, ProfileID: "default", BrokerID: "spokeo", RequestID: req.ID, Action: "wait", State: history.AISent}),
		s.historyStore.ClaimAIReply("default", "spokeo", fmt.Sprintf("draft:%d", reply.ID)),
	); err != nil {
		t.Fatal(err)
	}
	if rec := post(t, s, "/api/send/spokeo", nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "its reply is being handled") || len(relay.Recipients()) != 0 {
		t.Errorf("%d %s, wrote to %v", rec.Code, rec.Body.String(), relay.Recipients())
	}
}

// Only a form that could be sent counts as a try.
func TestRefusedLettersDoNotUseUpTheRateLimit(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	page := getLetters(t, s)
	for range 50 {
		if rec := approve(t, s, page); rec.Code != http.StatusBadRequest {
			t.Fatalf("nothing ticked: %d", rec.Code)
		}
	}
	waitForJob(t, sentJob(t, s, approve(t, s, page, broker.OperatorIDs[0])))
}

func TestStartingEveryoneForSomebodyElseTooIsRefused(t *testing.T) {
	s := allBrokersServer(t)
	token := everyone(t, getLetters(t, s))
	setOptions(s, func(c *config.Config) { c.Schedule.SendRequests = true })
	rec := post(t, s, "/letters/everyone", url.Values{"action": {"start"}, "everyone": {token}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Check my mailbox only") || s.getConfig().Schedule.Enabled {
		t.Errorf("start: %d", rec.Code)
	}
}

func TestLettersPageSaysWhatElseStarts(t *testing.T) {
	s := allBrokersServer(t)
	const runs, letters, reply = "turns on automatic runs for every profile", "send companies the letters you approved", "send companies your reply about web forms"
	if strings.Contains(getLetters(t, s), runs) {
		t.Error("nothing else is set up")
	}
	setOptions(s, func(c *config.Config) {
		c.Inbox = config.InboxConfig{Enabled: true, Email: "a@example.org"}
		c.Options.FormReplyApproved = formreply.Digest()
	})
	if page := getLetters(t, s); !strings.Contains(page, runs) || !strings.Contains(page, reply) || strings.Contains(page, letters) {
		t.Error("with the form reply")
	}
	setOptions(s, func(c *config.Config) {
		c.AIReplies = config.AIReplies{On: true, APIKey: "made-up", Letters: []string{aireply.Digest("appeal")}}
	})
	if page := getLetters(t, s); !strings.Contains(page, letters) {
		t.Error("with AI letters")
	}
}

// Claude's sends are jobs of this server too.
func TestSendAllDuringAnotherSend(t *testing.T) {
	s, _, held, job := sendingLetters(t, func(*config.Config) {})
	setOptions(s, func(c *config.Config) { c.Options.NoticesSeen = []string{sendGateID("default")} })
	_, err := s.startSend(func(e *actions.Env) (*Job, error) {
		return e.StartJob(s.getConfig().GetProfiles()[1], nil, false, s.jobManager)
	})
	if err == nil || err.Error() != "A send is running already. Try again once it finishes." {
		t.Errorf("err = %v", err)
	}
	held.Release()
	waitForJob(t, job)
}

func TestLettersPageShowsEachDifferentLetter(t *testing.T) {
	s := allBrokersServer(t)
	s.brokers().Brokers = append(s.brokers().Brokers, broker.Broker{ID: "ai", Name: "Made-up AI", Email: "privacy@ai.example", Region: "us", Category: "ai-provider"})
	if page := getLetters(t, s); strings.Contains(page, "Made-up AI") || !strings.Contains(page, "and the same to each company below</dd>") || !strings.Contains(page, "each one gets the same short letter.") {
		t.Error("with one letter")
	}
	setOptions(s, func(c *config.Config) { c.Options.AIProviders = true })
	if strings.Contains(getLetters(t, s), "the same short letter") {
		t.Error("the page says everyone gets the same letter")
	}
	for _, want := range []string{"and the same to each company below that is not named in another letter</dd>", "<dd>Made-up AI</dd>", "Personal Data in AI Services"} {
		if !strings.Contains(getLetters(t, s), want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}
