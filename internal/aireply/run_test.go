// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
)

type fakeSender struct {
	got []email.Message
	res email.Result
}

func (f *fakeSender) Send(_ context.Context, m email.Message) email.Result {
	f.got = append(f.got, m)
	if f.res.Error != nil {
		return f.res
	}
	return email.Result{Success: true, MessageID: "<sent@example.com>"}
}

// fakeClaude answers by the company's name, or by default.
type fakeClaude struct {
	got     []Question
	answers map[string]Answer
	err     error
}

func (f *fakeClaude) Ask(_ context.Context, q Question) (Answer, Usage, error) {
	f.got = append(f.got, q)
	return f.answers[q.Company], Usage{Input: 1000, Output: 1000}, f.err // costs $0.024
}

type world struct {
	t      *testing.T
	cfg    *config.Config
	store  *history.Store
	list   []broker.Broker
	sender *fakeSender
	claude *fakeClaude
	now    time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	cfg := &config.Config{
		Email:     config.EmailConfig{From: "jane@example.com", SMTP: config.SMTPConfig{Host: "smtp.example.com"}},
		Profiles:  []config.NamedProfile{{ID: "default", Profile: jane()}},
		AIReplies: config.AIReplies{On: true, APIKey: "k", Allow: []string{"phone"}},
	}
	cfg.Options.DailySendLimit, cfg.Options.RateLimitMs = 450, 1
	for _, l := range Letters {
		cfg.AIReplies.Letters = append(cfg.AIReplies.Letters, Digest(l.ID))
	}
	return &world{t: t, cfg: cfg, store: s, sender: &fakeSender{}, claude: &fakeClaude{answers: map[string]Answer{}}, now: time.Now()}
}

// asked records a letter to a new company, sent days ago.
func (w *world) asked(id string, days int) {
	w.t.Helper()
	if !slices.ContainsFunc(w.list, func(b broker.Broker) bool { return b.ID == id }) {
		w.list = append(w.list, broker.Broker{ID: id, Name: id, Email: "privacy@" + id + ".example", Website: "https://" + id + ".example"})
	}
	if err := w.store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Template: "tdpsa", Status: history.StatusSent, MessageID: "<letter@example.com>", SentAt: w.now.AddDate(0, 0, -days)}); err != nil {
		w.t.Fatal(err)
	}
}

// says stores a reply, received ago before now, and what Claude makes of it.
func (w *world) says(id, body string, ago time.Duration, a Answer, change ...func(*history.BrokerResponse)) int64 {
	w.t.Helper()
	r := &history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, ResponseType: "unknown", EmailBody: body, NeedsReview: true,
		EmailFrom: "Help <help@" + id + ".example>", EmailSubject: "RE: Your request", MessageID: "<" + body + "@" + id + ".example>", ReceivedAt: w.now.Add(-ago)}
	for _, c := range change {
		c(r)
	}
	if err := w.store.AddBrokerResponse(r); err != nil {
		w.t.Fatal(err)
	}
	w.claude.answers[id] = a
	return r.ID
}

func (w *world) deps() Deps { return Deps{w.cfg, w.store, w.list, w.claude, w.sender} }

func (w *world) run() (Report, error) {
	return Run(context.Background(), w.deps(), w.cfg.Profiles[0], w.now)
}

func (w *world) mustRun() Report {
	w.t.Helper()
	r, err := w.run()
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) review(id int64) history.AIReview {
	w.t.Helper()
	r, err := w.store.AIReview(id, "default")
	if err != nil || r == nil {
		w.t.Fatalf("no decision about reply %d: %v", id, err)
	}
	return *r
}

func (w *world) stage(id string) history.PipelineStatus {
	w.t.Helper()
	list, err := w.store.LatestRequests("default")
	if err != nil {
		w.t.Fatal(err)
	}
	for _, r := range list {
		if r.BrokerID == id {
			return r.PipelineStatus
		}
	}
	w.t.Fatal("no request to " + id)
	return ""
}

var (
	refusal = Answer{Action: ActionRefused, Summary: "It said no.", Quote: "We can not act on this."}
	phone   = Answer{Action: ActionDetails, Summary: "It wants your phone.", Quote: "Send your phone.", Asked: []string{"phone"}}
	working = Answer{Action: ActionWait, Summary: "Working on it."}
	wantsID = Answer{Action: ActionYou, Summary: "It wants ID.", Quote: "Send your ID now.", Asked: []string{"government_id"}, Draft: "I won't send ID. [NAME]"}
)

func TestRunRecordsPlainAnswers(t *testing.T) {
	w := newWorld(t)
	for id, c := range map[string]struct {
		body   string
		answer Answer
		stage  history.PipelineStatus
	}{
		"gone":  {"We deleted your data, Jane.", Answer{Action: ActionRemoved, Quote: "We deleted your data, [FIRST NAME]."}, history.PipelineConfirmed},
		"none":  {"We hold nothing on you.", Answer{Action: ActionNoData, Quote: "We hold nothing on you."}, history.PipelineNoData},
		"wait":  {"We got it.", working, history.PipelineAwaitingResponse},
		"forms": {"Use our form.", Answer{Action: ActionFormOnly}, history.PipelineFormRequired},
	} {
		w.asked(id, 5)
		reply := w.says(id, c.body, time.Hour, c.answer)
		w.mustRun()
		if got := w.stage(id); got != c.stage {
			t.Errorf("%s is %s, want %s", id, got, c.stage)
		}
		if r := w.review(reply); r.State != history.AIDone || r.Cost == 0 || strings.Contains(r.Quote, "[") {
			t.Errorf("%s: %+v", id, r)
		}
	}
	if len(w.sender.got) != 0 {
		t.Errorf("sent %v", w.sender.got)
	}
	if n := len(w.claude.got); n != 4 {
		t.Errorf("%d questions for 4 replies", n)
	}
	for _, q := range w.claude.got {
		if strings.Contains(q.Text+q.Subject, "Jane") {
			t.Errorf("the name left the computer: %+v", q)
		}
	}
	w.mustRun()
	if n := len(w.claude.got); n != 4 {
		t.Error("a reply was read twice")
	}
}

func TestRunSendsLettersOnceToTheCompany(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	first := w.says("acme", "Send your phone.", 3*time.Hour, phone)
	if r := w.mustRun(); !slices.Equal(r.Sent, []string{"acme"}) {
		t.Fatalf("report %+v", r)
	}
	m := w.sender.got[0]
	if m.To != "help@acme.example" || m.Subject != "Re: Your request" || !strings.Contains(m.Body, "512-555-0177") || m.InReplyTo == "" || m.References[0] != "<letter@example.com>" {
		t.Errorf("sent %+v", m)
	}
	if r := w.review(first); r.State != history.AISent || r.Sent != m.Body || r.Letter != LetterDetails {
		t.Errorf("review %+v", r)
	}
	again := w.says("acme", "Send your phone. Again.", 2*time.Hour, Answer{Action: ActionDetails, Quote: "Send your phone.", Asked: []string{"phone"}})
	w.mustRun()
	if len(w.sender.got) != 1 || w.review(again).State != history.AIWaiting {
		t.Errorf("%d letters; the second request for details is %s", len(w.sender.got), w.review(again).State)
	}
	w.says("acme", "We can not act on this.", time.Hour, refusal)
	w.mustRun()
	if len(w.sender.got) != 2 || !strings.Contains(w.sender.got[1].Body, "541.053") || w.stage("acme") != history.PipelineRejected {
		t.Errorf("no appeal: %+v", w.sender.got)
	}
	if n, _ := w.store.CountSentSince("default", w.now.Add(-time.Hour)); n != 2 {
		t.Errorf("%d of 2 letters count towards the daily limit", n)
	}
}

func TestRunHandsOverWhatNeedsAPerson(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "Send your ID now.", time.Hour, wantsID, func(r *history.BrokerResponse) { r.ResponseType, r.NeedsReview = "success", false })
	if err := w.store.OverridePipelineStatus("default", "acme", history.PipelineConfirmed); err != nil {
		t.Fatal(err)
	}
	if r := w.mustRun(); !slices.Equal(r.Waiting, []string{"acme"}) {
		t.Errorf("report %+v", r)
	}
	if r := w.review(id); r.State != history.AIWaiting || !strings.Contains(r.Draft, "Jane") || r.Reason == "" {
		t.Errorf("review %+v", r)
	}
	if got := w.stage("acme"); got != history.PipelineAwaitingResponse {
		t.Errorf("the simple rules' wrong \"done\" stands: %s", got)
	}
}

func TestRunRecordsNothingFromAnUnknownSender(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*history.BrokerResponse)
		answer Answer
	}{
		"held":                 {func(r *history.BrokerResponse) { r.ResponseType, r.Unverified = "success", true }, Answer{Action: ActionRemoved, Quote: "We deleted your data."}},
		"unconfirmed":          {func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed }, Answer{Action: ActionRemoved, Quote: "We deleted your data."}},
		"unconfirmed, no data": {func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed }, Answer{Action: ActionNoData, Quote: "We deleted your data."}},
		"unconfirmed, form":    {func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed }, Answer{Action: ActionFormOnly}},
		"unconfirmed, refusal": {func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed }, Answer{Action: ActionRefused, Quote: "We deleted your data."}},
	} {
		w := newWorld(t)
		w.asked("acme", 5)
		before := w.stage("acme")
		id := w.says("acme", "We deleted your data.", time.Hour, c.answer, c.change)
		was, _ := w.store.GetBrokerResponseByID(id, "default")
		w.mustRun()
		if w.stage("acme") != before || w.review(id).State != history.AIWaiting {
			t.Errorf("%s: stage %s, %+v", name, w.stage("acme"), w.review(id))
		}
		if r, _ := w.store.GetBrokerResponseByID(id, "default"); r.Unverified != was.Unverified || r.Sender != was.Sender || r.ResponseType != was.ResponseType {
			t.Errorf("%s: the reply now counts as %+v", name, r)
		}
	}
}

func TestRunLeavesRepliesAlone(t *testing.T) {
	for name, change := range map[string]func(*world, *history.BrokerResponse){
		"switched off":   func(w *world, _ *history.BrokerResponse) { w.cfg.AIReplies.On = false },
		"no key":         func(w *world, _ *history.BrokerResponse) { w.cfg.AIReplies.APIKey = "" },
		"a bounce":       func(_ *world, r *history.BrokerResponse) { r.ResponseType = "bounced" },
		"an old reply":   func(w *world, r *history.BrokerResponse) { r.ReceivedAt = w.now.AddDate(0, 0, -31) },
		"at the limit":   func(w *world, _ *history.BrokerResponse) { w.cfg.AIReplies.MonthlyLimit = 0.001; w.spend(0.002) },
		"sorted by hand": nil,
	} {
		w := newWorld(t)
		w.asked("acme", 40)
		id := w.says("acme", "We can not act on this.", time.Hour, refusal, func(r *history.BrokerResponse) {
			if change != nil {
				change(w, r)
			}
		})
		if change == nil {
			if err := w.store.SetBrokerResponseType(id, "default", "pending"); err != nil {
				t.Fatal(err)
			}
		}
		w.mustRun()
		if len(w.claude.got) != 0 || len(w.sender.got) != 0 {
			t.Errorf("%s: %d questions, %d letters", name, len(w.claude.got), len(w.sender.got))
		}
	}
}

func (w *world) spend(cost float64) {
	if err := w.store.SaveAIReview(&history.AIReview{ResponseID: 999, ProfileID: "other", BrokerID: "x", State: history.AIDone, Cost: cost}); err != nil {
		w.t.Fatal(err)
	}
}

func TestRunHoldsLettersBack(t *testing.T) {
	for name, change := range map[string]func(*world){
		"dry run":            func(w *world) { w.cfg.Options.DryRun = true },
		"daily limit":        func(w *world) { w.cfg.Options.DailySendLimit = 1; w.asked("other", 0) },
		"no mail account":    func(w *world) { w.cfg.Email = config.EmailConfig{} },
		"mail server is out": func(w *world) { w.sender.res = email.Result{Error: errors.New("connection refused")} },
	} {
		w := newWorld(t)
		w.asked("acme", 5)
		id := w.says("acme", "We can not act on this.", time.Hour, refusal)
		clean := *w.cfg
		change(w)
		_, _ = w.run()
		if got := w.review(id); got.State != history.AIQueued {
			t.Errorf("%s: %s", name, got.State)
		}
		w.cfg, w.sender = &clean, &fakeSender{}
		w.now = w.now.Add(25 * time.Hour)
		w.mustRun()
		if len(w.sender.got) != 1 || len(w.claude.got) != 1 {
			t.Errorf("%s, then fine: %d letters, %d questions", name, len(w.sender.got), len(w.claude.got))
		}
	}
}

func TestRunNeverRepeatsALetterThatMayHaveGone(t *testing.T) {
	for name, res := range map[string]email.Result{
		"uncertain": {Error: errors.New("no final answer"), Uncertain: true},
		"refused":   {Error: errors.New("550 no such user"), Rejected: true},
	} {
		w := newWorld(t)
		w.asked("acme", 5)
		id := w.says("acme", "We can not act on this.", time.Hour, refusal)
		w.sender.res = res
		if _, err := w.run(); err == nil {
			t.Errorf("%s: no error", name)
		}
		if r := w.review(id); r.State != history.AIWaiting || r.Reason == "" {
			t.Errorf("%s: %+v", name, r)
		}
		w.sender.res = email.Result{}
		w.mustRun()
		if len(w.sender.got) != 1 {
			t.Errorf("%s: sent %d times", name, len(w.sender.got))
		}
	}
}

func TestQueuedLetterIsDroppedOrOfferedWhenThingsChange(t *testing.T) {
	queued := func(t *testing.T) (*world, int64) {
		w := newWorld(t)
		w.asked("acme", 5)
		id := w.says("acme", "We can not act on this.", 2*time.Hour, refusal)
		w.cfg.Options.DryRun = true
		w.mustRun()
		w.cfg.Options.DryRun = false
		return w, id
	}
	w, id := queued(t)
	w.says("acme", "We deleted it after all.", time.Hour, Answer{Action: ActionRemoved, Quote: "We deleted it after all."})
	w.mustRun()
	if len(w.sender.got) != 0 || w.review(id).State != history.AIDone || w.stage("acme") != history.PipelineConfirmed {
		t.Errorf("appealed a company that gave in: %+v", w.review(id))
	}
	w, id = queued(t)
	w.cfg.AIReplies.Letters = nil
	w.mustRun()
	if r := w.review(id); len(w.sender.got) != 0 || r.State != history.AIWaiting || !strings.Contains(r.Draft, "541.053") {
		t.Errorf("approval withdrawn: %+v", r)
	}
}

func TestRunGivesUpAfterThreeTries(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "Hello there.", time.Hour, Answer{})
	w.claude.err = errors.New("Claude gave no usable answer")
	for try, want := range []string{history.AIRetry, history.AIRetry, history.AIWaiting, history.AIWaiting} {
		_, _ = w.run()
		if got := w.review(id).State; got != want {
			t.Errorf("after run %d: %s, want %s", try+1, got, want)
		}
	}
	if r := w.review(id); r.Tries != 3 || r.Cost < 0.07 || len(w.claude.got) != 3 {
		t.Errorf("%d questions, %+v", len(w.claude.got), r)
	}
}

func TestRunAsksNothingAboutAnEmptyEmail(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "> my own letter", time.Hour, working)
	w.mustRun()
	if len(w.claude.got) != 0 || w.review(id).State != history.AIWaiting {
		t.Errorf("%d questions, %+v", len(w.claude.got), w.review(id))
	}
}

// An automatic "we got it" after a real question does not bury the question.
func TestALaterAcknowledgementKeepsTheQuestion(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "Send your ID now.", 2*time.Hour, wantsID)
	w.mustRun()
	w.says("acme", "We got your message.", time.Hour, working)
	w.mustRun()
	if got := w.review(id).State; got != history.AIWaiting {
		t.Errorf("the question is %s", got)
	}
	w.says("acme", "We deleted it.", time.Minute, Answer{Action: ActionRemoved, Quote: "We deleted it."})
	w.mustRun()
	if got := w.review(id).State; got != history.AIDone {
		t.Errorf("after the company gave in, the question is still %s", got)
	}
}

func TestOverdueLetter(t *testing.T) {
	for name, c := range map[string]struct {
		days   int
		answer Answer
		change func(*world)
		want   int
	}{
		"49 days":           {49, working, nil, 0},
		"50 days":           {50, working, nil, 1},
		"extension, 60":     {60, Answer{Action: ActionWait, Extension: true}, nil, 0},
		"extension, 95":     {95, Answer{Action: ActionWait, Extension: true}, nil, 1},
		"question open":     {60, wantsID, nil, 0},
		"not approved":      {60, working, func(w *world) { w.cfg.AIReplies.Letters = nil }, 0},
		"outside Texas":     {60, working, func(w *world) { w.cfg.Profiles[0].State = "OH" }, 0},
		"already confirmed": {60, Answer{Action: ActionRemoved, Quote: "Hello from us."}, nil, 0},
	} {
		w := newWorld(t)
		w.asked("acme", c.days)
		w.says("acme", "Hello from us.", 24*time.Hour, c.answer)
		if c.change != nil {
			c.change(w)
		}
		w.mustRun()
		w.mustRun()
		if len(w.sender.got) != c.want {
			t.Errorf("%s: %d letters, want %d", name, len(w.sender.got), c.want)
		} else if c.want == 1 && !strings.Contains(w.sender.got[0].Body, "541.052") {
			t.Errorf("%s: %s", name, w.sender.got[0].Body)
		}
	}
	w := newWorld(t)
	w.asked("silent", 60)
	w.mustRun()
	if len(w.sender.got) != 0 {
		t.Error("wrote to a company that never answered: it gets the repeat request instead")
	}
}

// A repeat after 31 days would restart the clock, so companies that answered
// are held back from it.
func TestHolding(t *testing.T) {
	w := newWorld(t)
	w.asked("answered", 40)
	w.says("answered", "Hello from us.", 24*time.Hour, working)
	w.asked("silent", 40)
	w.asked("old", 96)
	w.says("old", "Hello from us.", 24*time.Hour, Answer{Action: ActionWait, Extension: true})
	w.cfg.Options.DryRun = true
	w.mustRun()
	holding := func() []string {
		got, err := Holding(w.cfg, w.store, w.cfg.Profiles[0], w.now)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := holding(); !slices.Equal(got, []string{"answered"}) {
		t.Errorf("holding %v", got)
	}
	w.cfg.AIReplies.On = false
	if got := holding(); len(got) != 0 {
		t.Errorf("holding %v while switched off", got)
	}
}

func TestSendDraft(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "Send your ID now.", time.Hour, wantsID)
	w.mustRun()
	send := func(text string) error {
		return SendDraft(context.Background(), w.deps(), w.cfg.Profiles[0], w.review(id), text, w.now)
	}
	if send("I was born 02/03/1980") == nil || send("") == nil {
		t.Error("sent something it never may")
	}
	w.cfg.Options.DryRun = true
	if send("Hello") == nil {
		t.Error("sent in a dry run")
	}
	w.cfg.Options.DryRun = false
	if err := send("Please use my first letter."); err != nil {
		t.Fatal(err)
	}
	if err := send("Please use my first letter."); err == nil || len(w.sender.got) != 1 {
		t.Errorf("sent %d times: %v", len(w.sender.got), err)
	}
	if r := w.review(id); r.State != history.AISent || r.Sent != "Please use my first letter." || w.sender.got[0].To != "help@acme.example" {
		t.Errorf("%+v", r)
	}
	if r, _ := w.store.GetBrokerResponseByID(id, "default"); r.NeedsReview {
		t.Error("the answered email is still marked for review")
	}
}

func TestDailyEmail(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	w.says("acme", "Send your ID now.", time.Hour, wantsID)
	w.mustRun()
	notify := func() bool {
		sent, err := NotifyDaily(context.Background(), w.deps(), w.cfg.Profiles[0], w.now)
		if err != nil {
			t.Fatal(err)
		}
		return sent
	}
	w.cfg.AIReplies.NoDailyEmail = true
	if notify() {
		t.Error("sent although turned off")
	}
	w.cfg.AIReplies.NoDailyEmail = false
	if !notify() || w.sender.got[0].To != "jane@example.com" || !strings.Contains(w.sender.got[0].Body, "acme") {
		t.Fatalf("sent %+v", w.sender.got)
	}
	w.asked("beta", 5)
	w.says("beta", "Send your ID now.", time.Hour, wantsID)
	w.mustRun()
	if notify() {
		t.Error("two in one day")
	}
	w.now = w.now.AddDate(0, 0, 1)
	if !notify() || !strings.Contains(w.sender.got[1].Body, "2 ") {
		t.Errorf("nothing on the next day: %+v", w.sender.got)
	}
	w.now = w.now.AddDate(0, 0, 1)
	if notify() {
		t.Error("sent with nothing new")
	}
	w.cfg.AIReplies.DailyTo = "real@example.net"
	w.asked("gamma", 5)
	w.says("gamma", "Send your ID now.", time.Hour, wantsID)
	w.mustRun()
	if !notify() || w.sender.got[2].To != "real@example.net" {
		t.Errorf("not sent to the chosen address: %+v", w.sender.got)
	}
}

// "We are working on it" changes nothing, so it needs no person even when
// nothing vouches for the sender. Everything else does, and so does mail that
// DMARC calls forged.
func TestRunLetsAnUnconfirmedWaitThrough(t *testing.T) {
	sender := func(c history.SenderCheck, kind string) func(*history.BrokerResponse) {
		return func(r *history.BrokerResponse) { r.Sender, r.ResponseType = c, kind }
	}
	for name, c := range map[string]struct {
		change func(*history.BrokerResponse)
		answer Answer
		state  string
	}{
		"unclear":             {sender(history.SenderUnconfirmed, "unknown"), working, history.AIDone},
		"pending":             {sender(history.SenderUnconfirmed, "pending"), working, history.AIDone},
		"asks for something":  {sender(history.SenderUnconfirmed, "unknown"), Answer{Action: ActionWait, Asked: []string{"phone"}}, history.AIWaiting},
		"rules saw a form":    {sender(history.SenderUnconfirmed, "form_required"), working, history.AIWaiting},
		"rules saw a link":    {sender(history.SenderUnconfirmed, "confirmation_required"), working, history.AIWaiting},
		"rules saw a refusal": {sender(history.SenderUnconfirmed, "rejected"), working, history.AIWaiting},
		"DMARC failed":        {sender(history.SenderFailed, "pending"), working, history.AIWaiting},
		"held":                {func(r *history.BrokerResponse) { r.ResponseType, r.Unverified = "success", true }, working, history.AIWaiting},
	} {
		for _, stage := range []history.PipelineStatus{history.PipelineEmailSent, history.PipelineFormRequired, history.PipelineConfirmed} {
			w := newWorld(t)
			w.asked("acme", 5)
			if err := w.store.OverridePipelineStatus("default", "acme", stage); err != nil {
				t.Fatal(err)
			}
			id := w.says("acme", "We got it.", time.Hour, c.answer, c.change)
			was, _ := w.store.GetBrokerResponseByID(id, "default")
			w.mustRun()
			if got := w.review(id).State; got != c.state {
				t.Errorf("%s: %s, want %s", name, got, c.state)
			}
			if got := w.stage("acme"); got != stage {
				t.Errorf("%s: moved from %s to %s", name, stage, got)
			}
			r, _ := w.store.GetBrokerResponseByID(id, "default")
			if r.Sender != was.Sender || c.state == history.AIDone && (r.NeedsReview || !r.Reviewed || r.ResponseType != "pending") || c.state != history.AIDone && r.ResponseType != was.ResponseType {
				t.Errorf("%s: stored %+v", name, r)
			}
		}
	}
}

func TestOverdueLetterToAnUnconfirmedSenderIsOffered(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 60)
	w.says("acme", "We got it.", 24*time.Hour, working, func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed })
	rep := w.mustRun()
	w.mustRun()
	req, err := w.store.LatestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	if card := w.review(-req[0].ID); len(w.sender.got) != 0 || len(rep.Waiting) != 1 || card.State != history.AIWaiting || !strings.Contains(card.Draft, "541.052") || !strings.Contains(card.Reason, "could not verify") {
		t.Fatalf("%d sent, %+v, %+v", len(w.sender.got), rep, card)
	}
	// once left, it is not offered again
	card := w.review(-req[0].ID)
	card.State = history.AILeft
	if err := w.store.SaveAIReview(&card); err != nil {
		t.Fatal(err)
	}
	if rep := w.mustRun(); len(rep.Waiting) != 0 || w.review(card.ResponseID).State != history.AILeft {
		t.Errorf("offered twice: %+v", rep)
	}
}

// Once the deadline letter was offered, it is the person's: a later email that
// is vouched for doesn't send it after all.
// The person answered the company by hand instead of sending the letter. It is
// offered again, whoever the company's next email is from, and never sent alone.
func TestADeadlineLetterAnsweredByHandIsOfferedAgain(t *testing.T) {
	for _, unsure := range []bool{false, true} {
		w := newWorld(t)
		w.asked("acme", 60)
		w.says("acme", "We got it.", 24*time.Hour, working, func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed })
		w.mustRun()
		req, err := w.store.LatestRequests("default")
		if err != nil {
			t.Fatal(err)
		}
		card := w.review(-req[0].ID)
		card.State = history.AIDone
		if err := w.store.SaveAIReview(&card); err != nil {
			t.Fatal(err)
		}
		w.says("acme", "Still working on it.", time.Hour, working, func(r *history.BrokerResponse) {
			if unsure {
				r.Sender = history.SenderUnconfirmed
			}
		})
		w.mustRun()
		if got := w.review(card.ResponseID); len(w.sender.got) != 0 || got.State != history.AIWaiting || got.Draft == "" {
			t.Errorf("unsure %v: %d sent, now %s with the draft %q", unsure, len(w.sender.got), got.State, got.Draft)
		}
	}
}

func TestAnOfferedOverdueLetterIsNotSentLater(t *testing.T) {
	for _, state := range []string{history.AIWaiting, history.AISent, history.AILeft} {
		w := newWorld(t)
		w.asked("acme", 60)
		w.says("acme", "We got it.", 24*time.Hour, working, func(r *history.BrokerResponse) { r.Sender = history.SenderUnconfirmed })
		w.mustRun()
		req, err := w.store.LatestRequests("default")
		if err != nil {
			t.Fatal(err)
		}
		card := w.review(-req[0].ID)
		card.State = state
		if err := w.store.SaveAIReview(&card); err != nil {
			t.Fatal(err)
		}
		w.says("acme", "Still working on it.", time.Hour, working)
		w.mustRun()
		if len(w.sender.got) != 0 || w.review(card.ResponseID).State != state {
			t.Errorf("%s: %d sent, now %s", state, len(w.sender.got), w.review(card.ResponseID).State)
		}
	}
}
