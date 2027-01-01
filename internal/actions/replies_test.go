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
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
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
	for by, actor := range map[string]string{"mcp:test": "mcp:test", "web": "human"} {
		e, p, _ := replyEnv(t)
		e.By = by
		id := e.got(t, "acme", "success", time.Hour, func(r *history.BrokerResponse) { r.NeedsReview, r.Unverified = true, true })
		if err := e.Store.SaveAIReview(&history.AIReview{ResponseID: id, ProfileID: "default", BrokerID: "acme", State: history.AIWaiting}); err != nil {
			t.Fatal(err)
		}
		if err := e.SortReply(p, id, "rejected"); err != nil {
			t.Fatal(err)
		}
		if r := e.request(t, "acme"); r.PipelineStatus != history.PipelineRejected || r.PipelineActor != actor {
			t.Errorf("%s: request %s by %q", by, r.PipelineStatus, r.PipelineActor)
		}
		if r, _ := e.Store.GetBrokerResponseByID(id, "default"); r.ResponseType != "rejected" || r.NeedsReview || r.Sender != history.SenderUnconfirmed {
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
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request!", "Send your ID.")
	var r Refusal
	if _, err := e.PlanFiling(context.Background(), p, 30, "<a@onetrust.com>", "acme"); !errors.As(err, &r) {
		t.Errorf("two emails with one ID: %v", err)
	}
	if err := e.File(f); err != nil {
		t.Fatal(err)
	}
	got, _ := e.Store.GetBrokerResponsesForExport("default")
	if len(got) != 1 || !strings.Contains(got[0].EmailBody, "deleted") || got[0].BrokerID != "acme" || !got[0].Reviewed || got[0].Sender != history.SenderUnconfirmed {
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
		d := m.Digest()
		if j, ok := seen[d]; ok {
			t.Errorf("emails %d and %d look the same", i, j)
		}
		seen[d] = i
	}
}

func TestPlanSortSaysWhatFollows(t *testing.T) {
	const finished, stays, form, deadline, dropped = "stops writing to this company until", "stays as it is", "send the reply you approved", "deadline letter you approved", "is dropped"
	for name, c := range map[string]struct {
		kind  string
		from  history.PipelineStatus
		setup func(*testing.T, *Env, *history.BrokerResponse)
		after history.PipelineStatus
		want  []string
		not   []string
	}{
		"success":             {"success", history.PipelineEmailSent, nil, history.PipelineConfirmed, []string{finished + " " + time.Now().AddDate(0, 0, -5).Add(history.ConfirmedRecheck).Format(time.DateOnly)}, []string{form, deadline}},
		"no data":             {"no_data_held", history.PipelineEmailSent, nil, history.PipelineNoData, []string{finished}, nil},
		"reopens":             {"pending", history.PipelineConfirmed, nil, history.PipelineAwaitingResponse, []string{"counts as open again", deadline}, nil},
		"reopens a refusal":   {"pending", history.PipelineRejected, nil, history.PipelineAwaitingResponse, []string{deadline}, nil},
		"form":                {"form_required", history.PipelineEmailSent, nil, history.PipelineFormRequired, []string{form}, []string{deadline}},
		"form, not approved":  {"form_required", history.PipelineEmailSent, func(_ *testing.T, e *Env, _ *history.BrokerResponse) { e.Cfg.Options.FormReplyApproved = "" }, history.PipelineFormRequired, nil, []string{form}},
		"letter off":          {"pending", history.PipelineConfirmed, func(_ *testing.T, e *Env, _ *history.BrokerResponse) { e.Cfg.AIReplies.On = false }, history.PipelineAwaitingResponse, []string{"open again"}, []string{deadline}},
		"leave":               {Leave, history.PipelineAwaitingResponse, waits(history.AIWaiting), history.PipelineAwaitingResponse, []string{stays, deadline}, []string{dropped}},
		"leave, not read yet": {Leave, history.PipelineAwaitingResponse, nil, history.PipelineAwaitingResponse, []string{stays, deadline}, []string{dropped}},
		"leave a form":        {Leave, history.PipelineFormRequired, func(_ *testing.T, _ *Env, r *history.BrokerResponse) { r.ResponseType = "form_required" }, history.PipelineFormRequired, []string{form}, nil},
		"queued letter":       {"rejected", history.PipelineAwaitingResponse, waits(history.AIQueued), history.PipelineRejected, []string{dropped}, []string{deadline}},
		"older than the letter": {"success", history.PipelineEmailSent, func(_ *testing.T, _ *Env, r *history.BrokerResponse) { r.ReceivedAt = time.Now().AddDate(0, 0, -9) },
			history.PipelineEmailSent, []string{"stays open"}, []string{finished}},
	} {
		e, p, _ := replyEnv(t)
		p.State, p.Country = "TX", "US"
		e.Cfg.Options.FormReplyApproved = formreply.Digest()
		e.Cfg.AIReplies = config.AIReplies{On: true, APIKey: "k", Letters: []string{aireply.Digest(aireply.LetterOverdue)}}
		if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: "acme", Template: "tdpsa", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, -5).Add(time.Second)}); err != nil {
			t.Fatal(err)
		}
		if err := e.Store.OverridePipelineStatus("default", "acme", c.from); err != nil {
			t.Fatal(err)
		}
		id := e.got(t, "acme", "unknown", time.Hour, func(r *history.BrokerResponse) {
			r.NeedsReview = true
			if c.setup != nil {
				c.setup(t, e, r)
			}
		})
		s, err := e.PlanSort(p, id, c.kind)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		said := strings.Join(s.Follows, " ")
		for _, w := range c.want {
			if !strings.Contains(said, w) {
				t.Errorf("%s: %q lacks %q", name, said, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(said, n) {
				t.Errorf("%s: %q says %q", name, said, n)
			}
		}
		if s.Before != c.from || s.After != c.after || e.request(t, "acme").PipelineStatus != c.from {
			t.Errorf("%s: from %s to %s, now %s", name, s.Before, s.After, e.request(t, "acme").PipelineStatus)
		}
		if err := e.Sort(p, s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := e.request(t, "acme").PipelineStatus; got != c.after {
			t.Errorf("%s: became %s, not %s", name, got, c.after)
		}
	}
}

// waits puts the reply, the first one stored, on the list in this state.
func waits(state string) func(*testing.T, *Env, *history.BrokerResponse) {
	return func(t *testing.T, e *Env, _ *history.BrokerResponse) {
		if err := e.Store.SaveAIReview(&history.AIReview{ResponseID: 1, ProfileID: "default", BrokerID: "acme", Letter: aireply.LetterAppeal, State: state}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSortOnlyAsPlanned(t *testing.T) {
	for name, change := range map[string]func(*Env, int64) error{
		"the request": func(e *Env, _ int64) error {
			return e.Store.OverridePipelineStatus("default", "acme", history.PipelineFormFilled)
		},
		"the decision": func(e *Env, id int64) error {
			return e.Store.SaveAIReview(&history.AIReview{ResponseID: id, ProfileID: "default", BrokerID: "acme", State: history.AIQueued})
		},
		"the sender": func(e *Env, id int64) error {
			return e.Store.SetBrokerResponseSender(id, "default", history.SenderUnconfirmed, false)
		},
		"the email": func(e *Env, id int64) error { return e.Store.UpdateBrokerResponseBody(id, "default", "Other") },
	} {
		for _, kind := range []string{"success", Leave} {
			e, p, _ := replyEnv(t)
			id := e.got(t, "acme", "unknown", time.Hour, func(r *history.BrokerResponse) { r.NeedsReview = true })
			s, err := e.PlanSort(p, id, kind)
			if err != nil {
				t.Fatal(err)
			}
			if err := change(e, id); err != nil {
				t.Fatal(err)
			}
			var r Refusal
			if err := e.Sort(p, s); !errors.As(err, &r) || r.Kind != Changed {
				t.Errorf("%s changed, %s: %v", name, kind, err)
			}
			if got, _ := e.Store.GetBrokerResponseByID(id, "default"); got.Reviewed {
				t.Errorf("%s changed, %s: acted", name, kind)
			}
		}
	}
}

func TestPlanSortRefuses(t *testing.T) {
	e, p, _ := replyEnv(t)
	id := e.got(t, "acme", "pending", time.Hour)
	if err := e.Store.SaveAIReview(&history.AIReview{ResponseID: -7, ProfileID: "default", BrokerID: "acme", State: history.AIWaiting}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PlanSort(p, id, "nonsense"); !errors.Is(err, history.ErrBadReplyType) {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := e.PlanSort(p, 999, "pending"); !errors.Is(err, ErrNoReply) {
		t.Errorf("unknown reply: %v", err)
	}
	var r Refusal
	if _, err := e.PlanSort(p, -7, "pending"); !errors.As(err, &r) {
		t.Errorf("a deadline card was sorted: %v", err)
	}
	s, err := e.PlanSort(p, -7, Leave)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Sort(p, s); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PlanSort(p, -7, Leave); !errors.As(err, &r) {
		t.Errorf("left twice: %v", err)
	}
}

func TestFileReplyTakesTheRowThatWasPicked(t *testing.T) {
	e, p, srv := filingEnv(t)
	ctx := context.Background()
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", "We have deleted your personal data from our systems.")
	deliver(t, srv, "a@onetrust.com", "other@onetrust.com", "Your request (copy)", "We are working on it.")
	list, err := e.Unmatched(ctx, p, 30)
	at := slices.IndexFunc(list, func(m inbox.Email) bool { return m.From == "other@onetrust.com" })
	if err != nil || len(list) != 2 || at < 0 {
		t.Fatal(list, err)
	}
	var r Refusal
	if _, err := e.FileReply(ctx, p, 30, "a@onetrust.com", "", "acme"); !errors.As(err, &r) {
		t.Errorf("filed one without knowing which: %v", err)
	}
	_, err = e.FileReply(ctx, p, 30, "a@onetrust.com", list[at].Pick(), "acme")
	got, _ := e.Store.GetBrokerResponsesForExport("default")
	if err != nil || len(got) != 1 || got[0].EmailFrom != "other@onetrust.com" {
		t.Errorf("%v, stored %+v", err, got)
	}
	if left, err := e.Unmatched(ctx, p, 30); err != nil || len(left) != 1 || left[0].From != "noreply@onetrust.com" {
		t.Errorf("left %+v, %v", left, err)
	}
}

func TestPlanFilingSeesAnotherText(t *testing.T) {
	e, p, srv := filingEnv(t)
	at := time.Now().Truncate(time.Second)
	for _, body := range []string{"Hello", "Hello again"} {
		srv.DeliverWithHeaders(t, "INBOX", "noreply@onetrust.com", "Your request", body, at, "Message-ID: <a@onetrust.com>")
	}
	var r Refusal
	if _, err := e.PlanFiling(context.Background(), p, 30, "a@onetrust.com", "acme"); !errors.As(err, &r) || !strings.Contains(r.Text, "same Message-ID") {
		t.Errorf("two texts under one header: %v", err)
	}
}

func TestFileReplyOfAStoredEmail(t *testing.T) {
	for name, c := range map[string]struct {
		from    string
		archive bool
		said    string
		gone    int
	}{
		"same, no archive":   {"noreply@onetrust.com", false, "out of your inbox", 0},
		"same, archive":      {"noreply@onetrust.com", true, "not filed again", 1},
		"other sender, same": {"someone@else.example", true, "out of your inbox", 0},
	} {
		e, p, srv := filingEnv(t)
		e.Cfg.Inbox.AutoArchive = c.archive
		at := time.Now().Truncate(time.Second)
		srv.DeliverWithHeaders(t, "INBOX", "noreply@onetrust.com", "Your request", "Hello", at, "Message-ID: <b@onetrust.com>")
		// stored by a version that kept no Message-ID
		e.got(t, "acme", "pending", 0, func(r *history.BrokerResponse) {
			r.EmailSubject, r.ReceivedAt, r.EmailFrom, r.MessageID = "Your request", at, c.from, ""
		})
		before := srv.Count(t, "INBOX")
		var r Refusal
		if _, err := e.FileReply(context.Background(), p, 30, "b@onetrust.com", "", "acme"); !errors.As(err, &r) || !strings.Contains(r.Text, c.said) {
			t.Errorf("%s: %v", name, err)
		}
		if n := before - srv.Count(t, "INBOX"); n != c.gone {
			t.Errorf("%s: %d archived", name, n)
		}
		if got, _ := e.Store.GetBrokerResponses("default", "", false, -1); len(got) != 1 {
			t.Errorf("%s: stored %d", name, len(got))
		}
	}
}

// Classifying can take seconds, so neither the preview nor the filing may do it
// again while it holds the database.
func TestFilingUsesThePlannedReading(t *testing.T) {
	e, p, srv := filingEnv(t)
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", "We have deleted your personal data from our systems.")
	f, err := e.PlanFiling(context.Background(), p, 30, "a@onetrust.com", "acme")
	if err != nil {
		t.Fatal(err)
	}
	f.Type, f.classified.Type = inbox.ResponseRejected, inbox.ResponseRejected
	if said, err := e.filingFollows(p, e.request(t, "acme"), f); err != nil || strings.Contains(strings.Join(said, " "), "finished") {
		t.Errorf("the preview read it again: %q, %v", said, err)
	}
	if err := e.File(f); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.Store.GetBrokerResponses("default", "", false, -1); len(got) != 1 || got[0].ResponseType != "rejected" {
		t.Errorf("filing read it again: %+v", got)
	}
}

// What the box says follows must be what filing or sorting then does.
func TestFollowsMatchesTheOutcome(t *testing.T) {
	bodies := map[string]string{
		"success": "We have deleted your personal data from our systems.", "no_data_held": "We do not hold any personal data about you.", "rejected": "We cannot process your request and have to deny it.",
		"form_required": "Please submit your request through our online form: https://acme.example/opt-out", "pending": "We have received your request and will process it within 30 days.",
	}
	stages := []history.PipelineStatus{history.PipelineEmailSent, history.PipelineAwaitingResponse, history.PipelineFormRequired, history.PipelineAwaitingCaptcha, history.PipelineCaptchaSolved, history.PipelineFormFilled,
		history.PipelineAwaitingConfirmation, history.PipelineLinkOpened, history.PipelineRejected, history.PipelineNoData, history.PipelineFailed, history.PipelineConfirmed}
	letter := time.Now().AddDate(0, 0, -5)
	n := 0
	for kind, body := range bodies {
		for _, other := range []string{"", "pending", "success", "no_data_held"} {
			e, p, _ := replyEnv(t)
			for when, ago := range map[string]time.Duration{"before the letter": 6 * 24 * time.Hour, "first": 3 * 24 * time.Hour, "last": time.Hour} {
				for _, stage := range stages {
					for _, filing := range []bool{true, false} {
						n++
						id, name := fmt.Sprintf("company-%d", n), fmt.Sprintf("%s %s, other %q, %s, filing %v", kind, when, other, stage, filing)
						if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, Status: history.StatusSent, SentAt: letter}); err != nil {
							t.Fatal(err)
						}
						if err := e.Store.OverridePipelineStatus("default", id, stage); err != nil {
							t.Fatal(err)
						}
						if other != "" {
							e.got(t, id, other, 2*24*time.Hour)
						}
						var said []string
						var act func() error
						if filing {
							f := Filing{ProfileID: "default", Broker: broker.Broker{ID: id}, Email: inbox.Email{MessageID: "<" + id + ">", From: "noreply@onetrust.com", Subject: "Your request", Body: body, ReceivedAt: time.Now().Add(-ago), BrokerID: id, ManualMatch: true}}
							f.classified = inbox.ClassifyResponse(&f.Email)
							if f.Type = f.classified.Type; string(f.Type) != kind {
								t.Fatalf("%q counts as %s", body, f.Type)
							}
							var err error
							if said, err = e.filingFollows(p, e.request(t, id), f); err != nil {
								t.Fatal(name, err)
							}
							act = func() error { return e.File(f) }
						} else {
							s, err := e.PlanSort(p, e.got(t, id, "unknown", ago, func(r *history.BrokerResponse) { r.NeedsReview = true }), kind)
							if err != nil {
								t.Fatal(name, err)
							}
							said, act = s.Follows, func() error { return e.Sort(p, s) }
						}
						if got := e.request(t, id).PipelineStatus; got != stage {
							t.Fatalf("%s: planning moved it to %s", name, got)
						}
						if err := act(); err != nil {
							t.Fatal(name, err)
						}
						got, text := e.request(t, id).PipelineStatus, strings.Join(said, " ")
						for what, is := range map[string]bool{
							"counts as finished": finished(got) && got != stage, "stops writing": finished(got) && got != stage,
							"counts as open again": finished(stage) && !finished(got), "stays ": got == stage,
						} {
							if strings.Contains(text, what) != is {
								t.Errorf("%s: became %s, but the box says %q", name, got, text)
							}
						}
					}
				}
			}
		}
	}
}

func TestFilingGoesToAProfileThatExists(t *testing.T) {
	e, p, srv := filingEnv(t)
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", "Hello")
	f, err := e.PlanFiling(context.Background(), p, 30, "a@onetrust.com", "beta")
	if err != nil || f.ProfileID != "default" || f.Wrote {
		t.Errorf("never written to: %+v, %v", f, err)
	}
	p.ID = "jane"
	e.Cfg.Profiles = []config.NamedProfile{p}
	if f, err = e.PlanFiling(context.Background(), p, 30, "a@onetrust.com", "beta"); err != nil || f.ProfileID != "jane" {
		t.Errorf("no default profile: %q, %v", f.ProfileID, err)
	}
}

func TestFilingSaysWhatFollows(t *testing.T) {
	e, p, srv := filingEnv(t)
	const done = "We have deleted your personal data from our systems."
	deliver(t, srv, "a@onetrust.com", "noreply@onetrust.com", "Your request", done)
	srv.DeliverWithHeaders(t, "INBOX", "noreply@onetrust.com", "Your request", done, time.Now().AddDate(0, 0, -9), "Message-ID: <old@onetrust.com>")
	for id, want := range map[string]string{"a@onetrust.com": "stops writing", "old@onetrust.com": "stays open"} {
		f, err := e.PlanFiling(context.Background(), p, 30, id, "acme")
		if said := strings.Join(f.Follows, " "); err != nil || !strings.Contains(said, want) {
			t.Errorf("%s: %q, %v", id, said, err)
		}
	}
}

func TestThreadOrdersEmailsOfOneSecond(t *testing.T) {
	e, p, _ := replyEnv(t)
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	same := func(r *history.BrokerResponse) { r.ReceivedAt = at }
	first, second := e.got(t, "acme", "pending", 0, same), e.got(t, "acme", "pending", 0, same)
	th, err := e.Thread(p, first)
	if err != nil || len(th.Items) != 3 || th.Items[1].Email.ID != first || th.Items[2].Email.ID != second {
		t.Errorf("%+v, %v", th.Items, err)
	}
}
