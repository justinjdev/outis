// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/imaptest"
	"github.com/justinjdev/outis/internal/inbox"
	"github.com/justinjdev/outis/internal/smtptest"
)

// replyEnv is testEnv with a mail account on a test relay, and a letter to acme
// from five days ago.
func replyEnv(t *testing.T) (*Env, config.NamedProfile, *smtptest.Relay) {
	t.Helper()
	e, relay := testEnv(t), smtptest.Start(t)
	e.Cfg.Email = relay.Email("test@example.com")
	e.Cfg.Options.SendMode, e.Cfg.Options.DailySendLimit = "smtp", 10
	e.wrote(t, "acme", 5)
	return e, e.Cfg.Profiles[0], relay
}

func (e *Env) wrote(t *testing.T, id string, days int) {
	t.Helper()
	if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Template: "gdpr", Status: history.StatusSent, MessageID: "<letter-" + id + "@example.com>",
		PipelineStatus: history.PipelineEmailSent, SentAt: time.Now().AddDate(0, 0, -days)}); err != nil {
		t.Fatal(err)
	}
}

func (e *Env) got(t *testing.T, id, kind string, ago time.Duration, change ...func(*history.BrokerResponse)) int64 {
	t.Helper()
	r := &history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, ResponseType: kind, EmailFrom: "privacy@" + id + ".example", EmailSubject: "About " + ago.String(),
		EmailBody: "Text from " + ago.String(), MessageID: fmt.Sprintf("<%s@%s.example>", ago, id), Confidence: 0.9, ReceivedAt: time.Now().Add(-ago)}
	for _, c := range change {
		c(r)
	}
	if err := e.Store.AddBrokerResponse(r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func (e *Env) request(t *testing.T, id string) history.Record {
	t.Helper()
	r, err := e.latestRequest("default", id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRepliesNewestOrNeeding(t *testing.T) {
	e, p, _ := replyEnv(t)
	old := e.got(t, "acme", "pending", 3*time.Hour)
	review := e.got(t, "acme", "unknown", 2*time.Hour, func(r *history.BrokerResponse) { r.NeedsReview = true })
	waits := e.got(t, "beta", "rejected", time.Hour)
	for _, r := range []history.AIReview{{ResponseID: waits, BrokerID: "beta"}, {ResponseID: -7, BrokerID: "acme", Summary: "The deadline passed."}} {
		r.ProfileID, r.State = "default", history.AIWaiting
		if err := e.Store.SaveAIReview(&r); err != nil {
			t.Fatal(err)
		}
	}
	list := func(needing bool, offset, limit int) (ids []int64, total int) {
		t.Helper()
		rows, total, err := e.Replies(p, needing, offset, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids, total
	}
	if ids, total := list(false, 0, 10); total != 4 || !slices.Equal(ids, []int64{-7, waits, review, old}) {
		t.Errorf("all: %v of %d", ids, total)
	}
	if ids, total := list(true, 0, 10); total != 3 || !slices.Equal(ids, []int64{-7, waits, review}) {
		t.Errorf("needing: %v of %d", ids, total)
	}
	if ids, total := list(true, 1, 1); total != 3 || !slices.Equal(ids, []int64{waits}) {
		t.Errorf("a page: %v of %d", ids, total)
	}
	if ids, _ := list(false, 99, 10); len(ids) != 0 {
		t.Errorf("past the end: %v", ids)
	}
	other := p
	other.ID = "other"
	if rows, total, err := e.Replies(other, false, 0, 10); err != nil || total != 0 || len(rows) != 0 {
		t.Errorf("another profile sees %v, %v", rows, err)
	}
	_ = e.Store.Close()
	if _, _, err := e.Replies(p, false, 0, 10); err == nil {
		t.Error("a history that can't be read looks empty")
	}
}

func TestThreadIsOldestFirst(t *testing.T) {
	e, p, _ := replyEnv(t)
	first := e.got(t, "acme", "form_required", 40*time.Hour)
	second := e.got(t, "acme", "unknown", 30*time.Hour)
	e.got(t, "beta", "unknown", time.Hour)
	if err := e.Store.ClaimFormReply("default", "acme"); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.FinishFormReply("default", "acme", first, false); err != nil {
		t.Fatal(err)
	}
	if err := e.SendReply(context.Background(), p, second, e.plan(t, p, second, "My answer.")); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.ClaimAdIDReply(history.AdIDReply{ProfileID: "default", BrokerID: "acme", IDHash: "hash", Label: "phone"}); err != nil {
		t.Fatal(err)
	}
	th, err := e.Thread(p, second)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, i := range th.Items {
		kinds = append(kinds, i.Kind+" "+i.Status)
	}
	if want := []string{"request sent", "email ", "answer refused", "email ", "answer sent", "answer uncertain"}; !slices.Equal(kinds, want) {
		t.Fatalf("thread %q, want %q", kinds, want)
	}
	if f := th.Items[2]; f.Text != "" || !strings.Contains(f.Note, "no copy of the text") || f.ReplyID != first || !f.At.IsZero() {
		t.Errorf("form reply %+v", f)
	}
	if a := th.Items[4]; a.Text != "My answer." || a.ReplyID != second {
		t.Errorf("answer %+v", a)
	}
	if th.Reply.ID != second || th.Reply.EmailBody == "" || th.Items[1].Email.EmailBody == "" {
		t.Errorf("no text: %+v", th.Reply)
	}
	if _, err := e.Thread(p, 999); !errors.Is(err, ErrNoReply) {
		t.Errorf("unknown reply: %v", err)
	}
	p.ID = "other"
	if _, err := e.Thread(p, second); !errors.Is(err, ErrNoReply) {
		t.Errorf("another profile's reply: %v", err)
	}
}

func TestThreadKeepsTheReplyAskedFor(t *testing.T) {
	e, p, _ := replyEnv(t)
	oldest := e.got(t, "acme", "pending", 100*time.Hour)
	for i := range maxThreadEmails + 2 {
		e.got(t, "acme", "pending", time.Duration(i+1)*time.Hour)
	}
	th, err := e.Thread(p, oldest)
	if err != nil || th.LeftOut != 2 || !slices.ContainsFunc(th.Items, func(i ThreadItem) bool { return i.Email != nil && i.Email.ID == oldest }) {
		t.Errorf("left out %d, %v", th.LeftOut, err)
	}
}

func (e *Env) plan(t *testing.T, p config.NamedProfile, id int64, text string) aireply.Reply {
	t.Helper()
	r, err := e.PlanReply(p, id, text)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSendReplyOnlyAsPlanned(t *testing.T) {
	e, p, relay := replyEnv(t)
	id := e.got(t, "acme", "unknown", time.Hour)
	planned := e.plan(t, p, id, "Hello")
	kind := func(err error) RefusalKind {
		var r Refusal
		errors.As(err, &r)
		return r.Kind
	}

	e.Busy = func(string) bool { return true }
	if err := e.SendReply(context.Background(), p, id, planned); kind(err) != Busy {
		t.Errorf("during a send: %v", err)
	}
	e.Busy = nil
	e.Cfg.Email.From = "other@example.com"
	if err := e.SendReply(context.Background(), p, id, planned); kind(err) != Changed {
		t.Errorf("another sending address: %v", err)
	}
	if len(relay.Recipients()) != 0 {
		t.Fatal("sent")
	}
	e.Cfg.Email.From = "test@example.com"
	if err := e.SendReply(context.Background(), p, id, planned); err != nil || !slices.Equal(relay.Recipients(), []string{"privacy@acme.example"}) {
		t.Fatalf("%v, sent to %v", err, relay.Recipients())
	}
	if r, err := e.Store.AIReview(id, "default"); err != nil || r == nil || r.State != history.AISent || !strings.Contains(r.Reason, "AI assistant (test)") {
		t.Errorf("history %+v, %v", r, err)
	}
}

func TestPlanReplyNamesALockedPassword(t *testing.T) {
	e, p, _ := replyEnv(t)
	id := e.got(t, "acme", "unknown", time.Hour)
	e.Cfg.Email.SMTP.Password = "enc:v2:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="
	var r Refusal
	if _, err := e.PlanReply(p, id, "Hello"); !errors.As(err, &r) || r.Kind != Locked {
		t.Errorf("locked password: %v", err)
	}
}

func TestSortReplySaysWhoDidIt(t *testing.T) {
	for by, want := range map[string]struct {
		actor      string
		unverified bool
	}{"mcp:test": {"mcp:test", true}, "web": {"human", false}} {
		e, p, _ := replyEnv(t)
		e.By = by
		id := e.got(t, "acme", "success", time.Hour, func(r *history.BrokerResponse) { r.NeedsReview, r.Unverified = true, true })
		if err := e.Store.SaveAIReview(&history.AIReview{ResponseID: id, ProfileID: "default", BrokerID: "acme", State: history.AIWaiting}); err != nil {
			t.Fatal(err)
		}
		if err := e.SortReply(p, id, "rejected"); err != nil {
			t.Fatal(err)
		}
		if r := e.request(t, "acme"); r.PipelineStatus != history.PipelineRejected || r.PipelineActor != want.actor {
			t.Errorf("%s: request %s by %q", by, r.PipelineStatus, r.PipelineActor)
		}
		if r, _ := e.Store.GetBrokerResponseByID(id, "default"); r.ResponseType != "rejected" || r.NeedsReview || r.Unverified != want.unverified {
			t.Errorf("%s: reply %+v", by, r)
		}
		r, _ := e.Store.AIReview(id, "default")
		if r.State != history.AIDone || strings.Contains(r.Reason, "AI assistant") != (by != "web") || strings.Contains(r.Reason, "yourself") != (by == "web") {
			t.Errorf("%s: decision %+v", by, r)
		}
		if err := e.SortReply(p, id, "nonsense"); !errors.Is(err, history.ErrBadReplyType) {
			t.Errorf("unknown kind: %v", err)
		}
		if err := e.SortReply(p, 999, "pending"); !errors.Is(err, ErrNoReply) {
			t.Errorf("unknown reply: %v", err)
		}
	}
}

// A stage somebody else set is not claimed by a sort that changes nothing.
func TestSortReplyLeavesAnOldSignature(t *testing.T) {
	e, p, _ := replyEnv(t)
	id := e.got(t, "acme", "pending", time.Hour)
	e.got(t, "acme", "pending", time.Minute) // newer, so sorting the older one moves nothing
	if err := e.Store.OverridePipelineStatus("default", "acme", history.PipelineAwaitingResponse); err != nil {
		t.Fatal(err)
	}
	if err := e.SortReply(p, id, "rejected"); err != nil {
		t.Fatal(err)
	}
	if r := e.request(t, "acme"); r.PipelineActor != "human" || r.PipelineStatus != history.PipelineAwaitingResponse {
		t.Errorf("request %s by %q", r.PipelineStatus, r.PipelineActor)
	}
}

func TestLeaveReply(t *testing.T) {
	e, p, _ := replyEnv(t)
	id := e.got(t, "acme", "unknown", time.Hour, func(r *history.BrokerResponse) { r.NeedsReview = true })
	if err := e.LeaveReply(p, id); err != nil {
		t.Fatal(err)
	}
	r, _ := e.Store.AIReview(id, "default")
	if r == nil || r.State != history.AILeft || !strings.Contains(r.Reason, "AI assistant (test)") || r.BrokerID != "acme" {
		t.Errorf("decision %+v", r)
	}
	if _, total, err := e.Replies(p, true, 0, 10); err != nil || total != 0 {
		t.Errorf("%d still need the person, %v", total, err)
	}
	if got := e.request(t, "acme"); got.PipelineStatus != history.PipelineEmailSent {
		t.Errorf("the request moved to %s", got.PipelineStatus)
	}
	if err := e.LeaveReply(p, 999); !errors.Is(err, ErrNoReply) {
		t.Errorf("unknown reply: %v", err)
	}
	// an answer that went out stays one
	if _, err := e.PlanReply(p, id, "Hello"); err != nil {
		t.Errorf("a reply that was left can't be answered: %v", err)
	}
	if err := e.SendReply(context.Background(), p, id, e.plan(t, p, id, "Hello")); err != nil {
		t.Fatal(err)
	}
	if err := e.LeaveReply(p, id); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.Store.AIReview(id, "default"); r.State != history.AISent {
		t.Errorf("state %s", r.State)
	}
}

func filingEnv(t *testing.T) (*Env, config.NamedProfile, *imaptest.Server) {
	t.Helper()
	e, p, _ := replyEnv(t)
	srv := imaptest.StartWith(t, imaptest.Options{})
	e.Cfg.Inbox = srv.Inbox
	return e, p, srv
}

func deliver(t *testing.T, srv *imaptest.Server, id, from, subject, body string) {
	t.Helper()
	srv.DeliverWithHeaders(t, "INBOX", from, subject, body, time.Now(), "Message-ID: <"+id+">")
}

func TestFilingIsTheEmailThatWasPlanned(t *testing.T) {
	e, p, srv := filingEnv(t)
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", "We have deleted your personal data from our systems.")
	f, err := e.PlanFiling(context.Background(), p, 30, "<A@onetrust.com>", "acme")
	if err != nil || f.Email.From != "noreply@onetrust.com" || f.Broker.Name != "Acme Data" || f.ProfileID != "default" || f.Type != inbox.ResponseSuccess {
		t.Fatalf("%+v, %v", f, err)
	}
	if got, _ := e.Store.GetBrokerResponses("default", "", false, -1); len(got) != 0 {
		t.Fatal("planning stored something")
	}
	// another email takes the same Message-ID
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", "Send your ID.")
	var r Refusal
	if _, err := e.PlanFiling(context.Background(), p, 30, "<a@onetrust.com>", "acme"); !errors.As(err, &r) {
		t.Errorf("two emails with one ID: %v", err)
	}
	if err := e.File(f); err != nil {
		t.Fatal(err)
	}
	got, _ := e.Store.GetBrokerResponsesForExport("default")
	if len(got) != 1 || !strings.Contains(got[0].EmailBody, "deleted") || got[0].BrokerID != "acme" || !got[0].Reviewed {
		t.Errorf("stored %+v", got)
	}
	if r := e.request(t, "acme"); r.PipelineStatus != history.PipelineConfirmed || r.PipelineActor != "mcp:test" {
		t.Errorf("request %s by %q", r.PipelineStatus, r.PipelineActor)
	}
	if err := e.File(f); !errors.As(err, &r) || r.Kind != Changed {
		t.Errorf("filed twice: %v", err)
	}
}

func TestPlanFilingRefuses(t *testing.T) {
	e, p, srv := filingEnv(t)
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", "Hello")
	ctx := context.Background()
	if _, err := e.PlanFiling(ctx, p, 30, "nope@x", "acme"); !errors.Is(err, inbox.ErrNoSuchReply) {
		t.Errorf("unknown email: %v", err)
	}
	if _, err := e.PlanFiling(ctx, p, 30, "a@onetrust.com", "nope"); err == nil {
		t.Error("unknown company accepted")
	}
	e.Cfg.Inbox.Port = 1
	var ie InboxError
	if _, err := e.PlanFiling(ctx, p, 30, "a@onetrust.com", "acme"); !errors.As(err, &ie) {
		t.Errorf("no connection: %v", err)
	}
	e.Cfg.Inbox = config.InboxConfig{}
	var r Refusal
	if _, err := e.Unmatched(ctx, p, 30); !errors.As(err, &r) || r.Kind != Blocked {
		t.Errorf("no mailbox: %v", err)
	}
}

// JSON writes every broken byte the same way; the digest must not.
func TestFilingDigestTellsEmailsApart(t *testing.T) {
	seen := map[string]int{}
	for i, m := range []inbox.Email{{}, {From: "a\xff@x"}, {From: "a\xfe@x"}, {From: "a\ufffd@x"}, {Subject: "a"}, {Body: "a"}, {HTMLBody: "a"}, {MessageID: "a"}, {MessageID: "A"}, {ReceivedAt: time.Unix(1, 0)}} {
		d := Filing{Email: m}.Digest()
		if j, ok := seen[d]; ok {
			t.Errorf("emails %d and %d look the same", i, j)
		}
		seen[d] = i
	}
}
