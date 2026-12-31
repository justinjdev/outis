// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/formreply"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/smtptest"
)

var wordingValue = regexp.MustCompile(`name="wording" value="([0-9a-f]+)"`)

func formAnswer(t *testing.T, s *Server, id, link string, at time.Time) {
	t.Helper()
	if err := s.historyStore.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, ResponseType: "form_required", FormURL: link,
		EmailFrom: "privacy@" + id + ".example", EmailSubject: "Your request " + at.String(), MessageID: at.String() + "@" + id + ".example", ReceivedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := s.historyStore.OverridePipelineStatus("default", id, history.PipelineFormRequired); err != nil {
		t.Fatal(err)
	}
}

func TestFormReplyIsApprovedAsShown(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	page := getLetters(t, s)
	m := wordingValue.FindStringSubmatch(page)
	if m == nil || !strings.Contains(page, "That email has what you need to find my records") {
		t.Fatal("the page does not show the reply with a way to approve it")
	}
	if rec := post(t, s, "/letters/form-reply", url.Values{"action": {"approve"}, "wording": {"0abc"}}); rec.Code != http.StatusConflict || formreply.Approved(s.getConfig()) {
		t.Errorf("approved a wording the page did not show: %d", rec.Code)
	}
	if rec := post(t, s, "/letters/form-reply", url.Values{"action": {"approve"}, "wording": {m[1]}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	saved, err := config.Load(s.configPath)
	if err != nil || !formreply.Approved(saved) {
		t.Fatalf("approval not saved: %v", err)
	}
	if page = getLetters(t, s); wordingValue.MatchString(page) || !strings.Contains(page, "Stop sending this reply") {
		t.Error("the page does not say the reply is on")
	}
	if rec := post(t, s, "/letters/form-reply", url.Values{"action": {"stop"}}); rec.Code != http.StatusSeeOther || formreply.Approved(s.getConfig()) {
		t.Errorf("stop: %d", rec.Code)
	}
}

func TestInboxScanSendsTheApprovedFormReply(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	setOptions(s, func(c *config.Config) { c.Inbox = imapServer(t) })
	now := time.Now()
	asked(t, s, "infopay", now.AddDate(0, 0, -5), "")
	formAnswer(t, s, "infopay", "https://infopay.example/f", now.Add(-time.Hour))

	do(t, s, http.MethodPost, "/api/inbox/scan", true)
	if n := len(relay.Data()); n != 0 {
		t.Fatalf("%d replies went out before the approval", n)
	}
	if got := inGroup(t, homePage(t, s), groupYou); !strings.Contains(got, answerForm) {
		t.Errorf("not under Needs you: %s", got)
	}

	setOptions(s, func(c *config.Config) { c.Options.FormReplyApproved = formreply.Digest() })
	body := do(t, s, http.MethodPost, "/api/inbox/scan", true).Body.String()
	if !strings.Contains(body, "Asked infopay Inc to handle your request by email") {
		t.Errorf("scan result: %s", body)
	}
	if got := relay.Recipients(); len(got) != 1 || !strings.Contains(got[0], "privacy@infopay.example") {
		t.Fatalf("recipients = %v", got)
	}
	if got := inGroup(t, homePage(t, s), groupWaiting); !strings.Contains(got, "infopay Inc") || !strings.Contains(got, "Asked to do it by email") {
		t.Errorf("not under Waiting: %s", got)
	}
	do(t, s, http.MethodPost, "/api/inbox/scan", true)
	if n := len(relay.Data()); n != 1 {
		t.Errorf("%d replies after a second check, want 1", n)
	}

	formAnswer(t, s, "infopay", "", time.Now().Add(time.Second))
	if got := inGroup(t, homePage(t, s), groupYou); !strings.Contains(got, "infopay Inc") || !strings.Contains(got, answerForm) {
		t.Errorf("it insisted, but is not under Needs you: %s", got)
	}
}

// "Use the form on our website", without a link, needs the person too.
func TestHomeShowsAFormWithoutALink(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	asked(t, s, "infopay", time.Now().AddDate(0, 0, -5), "")
	formAnswer(t, s, "infopay", "", time.Now())
	if got := inGroup(t, homePage(t, s), groupYou); !strings.Contains(got, "infopay Inc") || !strings.Contains(got, `href="/pipeline?status=form_required"`) {
		t.Errorf("not under Needs you: %s", got)
	}
}
