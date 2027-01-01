// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

const testKey = "sk-ant-test-1234567890"

// standIn answers for Claude, by the company's name.
type standIn struct {
	answers map[string]aireply.Answer
	err     error
	keys    []string
}

func (c *standIn) Ask(_ context.Context, q aireply.Question) (aireply.Answer, aireply.Usage, error) {
	return c.answers[q.Company], aireply.Usage{Input: 1000, Output: 1000}, c.err
}

// aiServer is a Texas profile with AI replies on, every letter approved, and a
// stand-in for Claude.
func aiServer(t *testing.T) (*Server, *smtptest.Relay, *standIn) {
	t.Helper()
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	setOptions(s, func(c *config.Config) {
		c.Inbox = imapServer(t)
		c.AIReplies = config.AIReplies{On: true, APIKey: testKey}
		for _, l := range aireply.Letters {
			c.AIReplies.Letters = append(c.AIReplies.Letters, aireply.Digest(l.ID))
		}
		c.Profiles[0].Phone = "+1 512 555 0143"
	})
	claude := &standIn{answers: map[string]aireply.Answer{}}
	s.newAsker = func(key string) aireply.Asker { claude.keys = append(claude.keys, key); return claude }
	return s, relay, claude
}

// answers stores a company's reply to a letter from five days ago.
func answers(t *testing.T, s *Server, id, body string) int64 {
	t.Helper()
	asked(t, s, id, time.Now().AddDate(0, 0, -5), "")
	r := &history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id + " Inc", ResponseType: "unknown", EmailBody: body, NeedsReview: true,
		EmailFrom: "privacy@" + id + ".example", EmailSubject: "Your request", MessageID: "<1@" + id + ".example>", ReceivedAt: time.Now().Add(-time.Hour)}
	if err := s.historyStore.AddBrokerResponse(r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// waiting puts a card on the list without asking anyone.
func waiting(t *testing.T, s *Server, id, summary, draft string) int64 {
	t.Helper()
	n := answers(t, s, id, "Please write back.")
	if err := s.historyStore.SaveAIReview(&history.AIReview{ResponseID: n, ProfileID: "default", BrokerID: id, BrokerName: id + " Inc", Action: aireply.ActionDraft,
		Summary: summary, Quote: "Please write back.", Draft: draft, State: history.AIWaiting}); err != nil {
		t.Fatal(err)
	}
	return n
}

func aiReview(t *testing.T, s *Server, id int64) history.AIReview {
	t.Helper()
	r, err := s.historyStore.AIReview(id, "default")
	if err != nil || r == nil {
		t.Fatalf("no decision about %d: %v", id, err)
	}
	return *r
}

func TestAISettingsKeepTheKeyOffThePage(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	if got := page(t, s, "/settings"); !strings.Contains(got, "AI replies") || !strings.Contains(got, "30 days") {
		t.Fatal("Settings does not explain AI replies")
	}
	if s.getConfig().AIReplies.Active() {
		t.Fatal("on without being asked")
	}
	if rec := post(t, s, "/settings/ai", url.Values{"action": {"key"}, "key": {"  "}}); s.getConfig().AIReplies.On || !strings.Contains(rec.Body.String(), "Paste your key") {
		t.Error("accepted an empty key")
	}
	rec := post(t, s, "/settings/ai", url.Values{"action": {"key"}, "key": {" " + testKey + "\n"}})
	if !s.getConfig().AIReplies.Active() {
		t.Fatalf("not on: %d", rec.Code)
	}
	for _, body := range []string{rec.Body.String(), page(t, s, "/settings"), page(t, s, "/replies")} {
		if strings.Contains(body, testKey) || strings.Contains(body, s.getConfig().AIReplies.APIKey) {
			t.Error("a page shows the key")
		}
	}
	saved, err := config.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := config.Reveal(saved.AIReplies.APIKey); err != nil || key != testKey {
		t.Errorf("saved key = %q, %v", key, err)
	}
	post(t, s, "/settings/ai", url.Values{"action": {"off"}})
	if ai := s.getConfig().AIReplies; ai.On || ai.APIKey == "" {
		t.Errorf("off: on=%v, key kept=%v", ai.On, ai.APIKey != "")
	}
	post(t, s, "/settings/ai", url.Values{"action": {"on"}})
	if !s.getConfig().AIReplies.Active() {
		t.Error("did not turn on again")
	}
	post(t, s, "/settings/ai", url.Values{"action": {"forget"}})
	if ai := s.getConfig().AIReplies; ai.On || ai.APIKey != "" {
		t.Error("the key is still there")
	}
}

func TestAILetterIsApprovedAsShown(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	setOptions(s, func(c *config.Config) { c.AIReplies = config.AIReplies{On: true, APIKey: testKey} })
	if err := s.saveConfig(s.getConfig()); err != nil {
		t.Fatal(err)
	}
	body := page(t, s, "/settings")
	if !strings.Contains(body, "I am appealing your decision") || !strings.Contains(body, aireply.Digest(aireply.LetterAppeal)) {
		t.Fatal("Settings does not show the letters with a way to approve them")
	}
	if rec := post(t, s, "/settings/ai", url.Values{"action": {"approve"}, "letter": {aireply.LetterAppeal}, "wording": {"0abc"}}); rec.Code != http.StatusConflict || aireply.Approved(s.getConfig(), aireply.LetterAppeal) {
		t.Errorf("approved a wording the page did not show: %d", rec.Code)
	}
	post(t, s, "/settings/ai", url.Values{"action": {"approve"}, "letter": {aireply.LetterAppeal}, "wording": {aireply.Digest(aireply.LetterAppeal)}})
	if cfg := s.getConfig(); !aireply.Approved(cfg, aireply.LetterAppeal) || aireply.Approved(cfg, aireply.LetterOverdue) {
		t.Errorf("approved = %v", cfg.AIReplies.Letters)
	}
	post(t, s, "/settings/ai", url.Values{"action": {"stop"}, "letter": {aireply.LetterAppeal}})
	if aireply.Approved(s.getConfig(), aireply.LetterAppeal) {
		t.Error("still approved")
	}
	if rec := post(t, s, "/settings/ai", url.Values{"action": {"approve"}, "letter": {"nope"}, "wording": {""}}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown letter: %d", rec.Code)
	}
}

func TestAIChoicesAreSaved(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	setOptions(s, func(c *config.Config) { c.AIReplies = config.AIReplies{On: true, APIKey: testKey} })
	if err := s.saveConfig(s.getConfig()); err != nil {
		t.Fatal(err)
	}
	save := func(limit string, more url.Values) string {
		form := url.Values{"action": {"save"}, "limit": {limit}}
		for k, v := range more {
			form[k] = v
		}
		return post(t, s, "/settings/ai", form).Body.String()
	}
	save("2.50", url.Values{"allow": {"phone", "government_id", "birth"}, "daily": {"1"}})
	ai := s.getConfig().AIReplies
	if !slices.Equal(ai.Allow, []string{"phone"}) || ai.Limit() != 2.5 || ai.NoDailyEmail {
		t.Errorf("saved %+v", ai.Allow)
	}
	save("5", nil)
	if ai = s.getConfig().AIReplies; len(ai.Allow) != 0 || !ai.NoDailyEmail {
		t.Error("clearing the boxes did not save")
	}
	save("5", url.Values{"daily_to": {" real@example.net "}})
	if got := s.getConfig().AIReplies.DailyTo; got != "real@example.net" {
		t.Errorf("daily email goes to %q", got)
	}
	for _, bad := range []string{"nobody", "a@b.example\r\nBcc: c@d.example", "A <a@b.example>", "a@b.example, c@d.example"} {
		if body := save("5", url.Values{"daily_to": {bad}}); s.getConfig().AIReplies.DailyTo != "real@example.net" || !strings.Contains(body, "not an email address") {
			t.Errorf("address %q was accepted", bad)
		}
	}
	for _, bad := range []string{"", "0", "-1", "abc", "NaN", "Inf", "100000"} {
		if body := save(bad, nil); s.getConfig().AIReplies.Limit() != 5 || !strings.Contains(body, "between $1 and $1000") {
			t.Errorf("limit %q was accepted", bad)
		}
	}
}

func TestMailboxCheckLetsClaudeRead(t *testing.T) {
	s, relay, claude := aiServer(t)
	refused := answers(t, s, "infopay", "We cannot act on this request.")
	claude.answers["infopay Inc"] = aireply.Answer{Action: aireply.ActionRefused, Summary: "It says no.", Quote: "We cannot act on this request."}
	id := answers(t, s, "intelius", "Please send a photo of your ID.")
	claude.answers["intelius Inc"] = aireply.Answer{Action: aireply.ActionYou, Summary: "It wants a photo of your ID.", Quote: "Please send a photo of your ID.", Asked: []string{"government_id"}, Draft: "I won't send an ID."}

	body := do(t, s, http.MethodPost, "/api/inbox/scan", true).Body.String()
	for _, want := range []string{"Claude read 2 replies", "Answered infopay Inc", "1 reply needs you", `href="/replies"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the result does not say %q: %s", want, body)
		}
	}
	if len(claude.keys) == 0 || claude.keys[0] != testKey {
		t.Errorf("keys = %v", claude.keys)
	}
	sent := strings.Join(relay.Recipients(), " ")
	if !strings.Contains(sent, "privacy@infopay.example") || strings.Contains(sent, "intelius") {
		t.Errorf("recipients = %s", sent)
	}
	if aiReview(t, s, refused).State != history.AISent || aiReview(t, s, id).State != history.AIWaiting {
		t.Error("wrong states")
	}
	home := homePage(t, s)
	if got := inGroup(t, home, groupWaiting); !strings.Contains(got, "infopay Inc") || !strings.Contains(got, "Appealed") {
		t.Errorf("the appeal is not under Waiting: %s", got)
	}
	if got := inGroup(t, home, groupYou); !strings.Contains(got, "It wants a photo of your ID.") || !strings.Contains(got, fmt.Sprintf(`href="/replies#r%d"`, id)) || strings.Contains(got, "infopay") {
		t.Errorf("Needs you: %s", got)
	}
	if got := page(t, s, "/replies"); !strings.Contains(got, "I am appealing your decision") || !strings.Contains(got, "We cannot act on this request.") {
		t.Error("the list does not show what went out and why")
	}
}

func TestMailboxCheckReportsTrouble(t *testing.T) {
	s, _, claude := aiServer(t)
	answers(t, s, "infopay", "Hello.")
	claude.err = errors.New("<b>no answer</b>")
	if body := do(t, s, http.MethodPost, "/api/inbox/scan", true).Body.String(); !strings.Contains(body, "&lt;b&gt;no answer") {
		t.Errorf("the result hides the problem: %s", body)
	}
	setOptions(s, func(c *config.Config) { c.AIReplies.MonthlyLimit = 0.01 })
	if body := do(t, s, http.MethodPost, "/api/inbox/scan", true).Body.String(); !strings.Contains(body, "monthly limit") {
		t.Errorf("the result does not mention the limit: %s", body)
	}
	setOptions(s, func(c *config.Config) { c.AIReplies.On = false })
	claude.keys = nil
	do(t, s, http.MethodPost, "/api/inbox/scan", true)
	if claude.keys != nil {
		t.Error("asked Claude while off")
	}
}

func TestCardIsSentAsShown(t *testing.T) {
	s, relay, _ := aiServer(t)
	id := waiting(t, s, "infopay", "It asks <who> you are.", "Please use my first letter.")
	for _, path := range []string{"/replies", "/pipeline"} {
		got := page(t, s, path)
		for _, want := range []string{"infopay Inc", "It asks &lt;who&gt; you are.", "Please use my first letter.", fmt.Sprintf(`id="r%d"`, id), fmt.Sprintf(`href="/pipeline/responses/%d"`, id)} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
	}
	if rec := post(t, s, fmt.Sprintf("/replies/%d/send", id), url.Values{"text": {"Please use\r\nmy first letter."}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	if got := relay.Recipients(); len(got) != 1 || !strings.Contains(got[0], "privacy@infopay.example") {
		t.Fatalf("recipients = %v", got)
	}
	if r := aiReview(t, s, id); r.State != history.AISent || r.Sent != "Please use\nmy first letter." {
		t.Errorf("review = %q %q", r.State, r.Sent)
	}
	if rec := post(t, s, fmt.Sprintf("/replies/%d/send", id), url.Values{"text": {"Again"}}); rec.Code != http.StatusConflict || len(relay.Data()) != 1 {
		t.Errorf("a second click: %d, %d emails", rec.Code, len(relay.Data()))
	}
	if got := inGroup(t, homePage(t, s), groupYou); strings.Contains(got, "infopay") {
		t.Errorf("still under Needs you: %s", got)
	}
}

func TestEditThatAddsAWarningIsShownFirst(t *testing.T) {
	s, relay, _ := aiServer(t)
	id := waiting(t, s, "infopay", "It asks something.", "Hello.")
	send := func(form url.Values) (int, string) {
		rec := post(t, s, fmt.Sprintf("/replies/%d/send", id), form)
		return rec.Code, rec.Body.String()
	}
	const risky = "Call me at 512-555-0143."
	code, body := send(url.Values{"text": {risky}})
	if code != http.StatusConflict || len(relay.Data()) != 0 || !strings.Contains(body, "It gives out your phone numbers") || !strings.Contains(body, risky) {
		t.Fatalf("%d, %d emails", code, len(relay.Data()))
	}
	m := regexp.MustCompile(`name="seen" value="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the page does not say which warning it showed")
	}
	if code, body = send(url.Values{"text": {"My ID is [ID NUMBER]"}, "seen": {m[1]}}); code != http.StatusConflict || !strings.Contains(body, "blank to fill in") || len(relay.Data()) != 0 {
		t.Errorf("sent a blank: %d", code)
	}
	if code, _ = send(url.Values{"text": {risky}, "seen": {m[1]}}); code != http.StatusSeeOther || len(relay.Data()) != 1 {
		t.Errorf("after reading the warning: %d, %d emails", code, len(relay.Data()))
	}
}

func TestLeavingAndSortingTakeTheCardAway(t *testing.T) {
	s, relay, _ := aiServer(t)
	id := waiting(t, s, "infopay", "It asks something.", "Hello.")
	other := waiting(t, s, "intelius", "It asks something else.", "")
	if rec := post(t, s, fmt.Sprintf("/replies/%d/leave", id), nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("leave: %d", rec.Code)
	}
	if err := s.historyStore.SetBrokerResponseType(other, "default", "success"); err != nil {
		t.Fatal(err)
	}
	if aiReview(t, s, id).State != history.AILeft || aiReview(t, s, other).State != history.AIDone {
		t.Error("wrong states")
	}
	if got := page(t, s, "/replies"); strings.Contains(got, `action="/replies/`) {
		t.Error("a card is still there")
	}
	if got := inGroup(t, homePage(t, s), groupYou); strings.Contains(got, "infopay") || strings.Contains(got, "intelius") {
		t.Errorf("Needs you: %s", got)
	}
	if len(relay.Data()) != 0 {
		t.Error("something was sent")
	}
	if rec := post(t, s, "/replies/9999/leave", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown reply: %d", rec.Code)
	}
}

// Another profile's card can't be read or answered from this one.
func TestCardsStayWithTheirProfile(t *testing.T) {
	s, relay, _ := aiServer(t)
	id := waiting(t, s, "infopay", "It asks something.", "Hello.")
	for _, action := range []string{"send", "leave"} {
		req := loopbackRequest(http.MethodPost, fmt.Sprintf("/replies/%d/%s", id, action), strings.NewReader("text=Hello."))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(profileCookie("spouse"))
		rec := httptest.NewRecorder()
		if s.setupRouter().ServeHTTP(rec, req); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", action, rec.Code)
		}
	}
	if len(relay.Data()) != 0 || aiReview(t, s, id).State != history.AIWaiting {
		t.Error("the other profile changed it")
	}
}

func TestManualSendingShowsTextToCopy(t *testing.T) {
	s, _, _ := aiServer(t)
	waiting(t, s, "infopay", "It asks something.", "Hello.")
	setOptions(s, func(c *config.Config) { c.Email = config.EmailConfig{} })
	if got := page(t, s, "/replies"); strings.Contains(got, "/send\"") || !strings.Contains(got, "Copy it into your mail app") {
		t.Error("offers to send without a mail account")
	}
}

func TestAnsweringTheSameEmailTwiceWarnsFirst(t *testing.T) {
	s, relay, _ := aiServer(t)
	id := waiting(t, s, "infopay", "It wants an answer.", "")
	req, err := s.historyStore.LatestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	card := history.AIReview{ResponseID: -req[0].ID, ProfileID: "default", BrokerID: "infopay", BrokerName: "infopay Inc", RequestID: req[0].ID, Action: aireply.ActionOverdue, State: history.AIWaiting}
	if err := s.historyStore.SaveAIReview(&card); err != nil {
		t.Fatal(err)
	}
	send := func(id int64, form url.Values) { post(t, s, fmt.Sprintf("/replies/%d/send", id), form) }
	send(card.ResponseID, url.Values{"text": {"Please finish it."}})
	send(id, url.Values{"text": {"Hello"}})
	if n := len(relay.Recipients()); n != 1 {
		t.Fatalf("%d emails went out without a warning", n)
	}
	body := page(t, s, "/replies")
	m := regexp.MustCompile(`name="seen" value="(An answer already went out[^"]+)"`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, "<li>"+m[1]+"</li>") {
		t.Fatal("the card doesn't show the warning")
	}
	send(id, url.Values{"text": {"Hello"}, "seen": {m[1]}})
	if n := len(relay.Recipients()); n != 2 {
		t.Errorf("%d emails after reading it", n)
	}
}

func TestTheReplyPageKeepsSayingWhoIsUnconfirmed(t *testing.T) {
	s, _, _ := aiServer(t)
	id := answers(t, s, "acme", "We deleted it.")
	path, note := fmt.Sprintf("/pipeline/responses/%d", id), "couldn’t confirm that the company sent this email"
	if strings.Contains(page(t, s, path), note) {
		t.Error("said of an email from before this was kept")
	}
	if err := s.historyStore.SetBrokerResponseSender(id, "default", history.SenderUnconfirmed, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page(t, s, path), note) {
		t.Error("not said before sorting")
	}
	post(t, s, fmt.Sprintf("/api/pipeline/responses/%d/type", id), url.Values{"type": {"rejected"}})
	if r, _ := s.historyStore.GetBrokerResponseByID(id, "default"); r.ResponseType != "rejected" || r.Unverified || !strings.Contains(page(t, s, path), note) {
		t.Errorf("sorting hid it: %+v", r)
	}
}
