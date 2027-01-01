// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/inbox"
)

// What a reply needs from the person.
const (
	NeedsAnswer       = "answer"       // it waits on the Answers page
	NeedsReview       = "review"       // Outis isn't sure what it means
	NeedsForm         = "form"         // the company wants its web form used
	NeedsConfirmation = "confirmation" // it has a link to confirm the request
)

// ErrNoReply is a reply that is not there, or is another profile's.
var ErrNoReply = Refusal{Invalid, "There is no such reply for this profile. List the replies again and use an ID from there."}

// Reply is a company's email. A card that says a legal deadline passed
// answers no email: its ID is negative and it has no sender.
type Reply struct {
	history.BrokerResponse
	Review *history.AIReview // what was decided about it, if anything
	Needs  string            // NeedsAnswer and so on, or ""
}

// Replies lists p's replies without their text, newest first, and how many
// there are in all.
func (e *Env) Replies(p config.NamedProfile, onlyNeeding bool, offset, limit int) ([]Reply, int, error) {
	all, err := e.replies(p)
	if err != nil {
		return nil, 0, err
	}
	if onlyNeeding {
		all = slices.DeleteFunc(all, func(r Reply) bool { return r.Needs == "" })
	}
	start := min(max(offset, 0), len(all))
	return all[start:min(start+max(limit, 0), len(all))], len(all), nil
}

func (e *Env) replies(p config.NamedProfile) ([]Reply, error) {
	stored, err := e.Store.GetBrokerResponses(p.ID, "", false, -1)
	if err != nil {
		return nil, err
	}
	reviews, err := e.Store.AIReviews(p.ID, "", -1)
	if err != nil {
		return nil, err
	}
	items, err := e.Store.GetActionItems(p.ID)
	if err != nil {
		return nil, err
	}
	needs := map[int64]string{}
	for _, f := range items.Forms {
		needs[f.ResponseID] = NeedsForm
	}
	for _, c := range items.Confirms {
		needs[c.ID] = NeedsConfirmation
	}
	for _, r := range items.Reviews {
		needs[r.ID] = NeedsReview
	}
	decided := map[int64]*history.AIReview{}
	for _, r := range reviews {
		decided[r.ResponseID] = &r
		if r.State != history.AIWaiting {
			continue
		}
		needs[r.ResponseID] = NeedsAnswer
		if r.ResponseID < 0 {
			stored = append(stored, history.BrokerResponse{ID: r.ResponseID, ProfileID: p.ID, BrokerID: r.BrokerID, BrokerName: r.BrokerName, ReceivedAt: r.CreatedAt})
		}
	}
	out := make([]Reply, len(stored))
	for i, r := range stored {
		out[i] = Reply{BrokerResponse: r, Review: decided[r.ID], Needs: needs[r.ID]}
	}
	slices.SortStableFunc(out, func(a, b Reply) int {
		return cmp.Or(b.ReceivedAt.Compare(a.ReceivedAt), cmp.Compare(b.ID, a.ID))
	})
	return out, nil
}

// Kinds of ThreadItem.
const (
	ThreadRequest = "request" // a letter that asked the company to delete
	ThreadEmail   = "email"   // from the company
	ThreadAnswer  = "answer"  // to the company
)

// What became of an answer.
const (
	AnswerSent      = "sent"
	AnswerUncertain = "uncertain" // it may have gone out
	AnswerRefused   = "refused"   // the company's mail server did not take it
)

// maxThreadEmails is how many of a company's newest emails a thread holds.
const maxThreadEmails = 20

// ThreadItem is one step of a conversation.
type ThreadItem struct {
	Kind    string
	At      time.Time               // zero when Outis didn't keep it
	Status  string                  // of a request its history.Status, of an answer AnswerSent and so on
	Email   *history.BrokerResponse // of an email
	ReplyID int64                   // of an answer: the email it answers, 0 when unknown
	Text    string                  // of an answer, as it went out
	Note    string                  // why there is no Text, or why it did not go out

	order time.Time
}

// Thread is what was said between a person and a company.
type Thread struct {
	Reply   Reply // the one asked for
	Items   []ThreadItem
	LeftOut int // older emails that are not in Items
}

// Thread is the conversation around a reply, oldest first.
func (e *Env) Thread(p config.NamedProfile, responseID int64) (Thread, error) {
	all, err := e.replies(p)
	if err != nil {
		return Thread{}, err
	}
	at := slices.IndexFunc(all, func(r Reply) bool { return r.ID == responseID })
	if at < 0 {
		return Thread{}, ErrNoReply
	}
	t := Thread{Reply: all[at]}
	company := t.Reply.BrokerID
	received := map[int64]time.Time{}
	emails := 0
	for _, r := range all { // newest first
		if r.BrokerID != company || r.ID < 0 {
			continue
		}
		received[r.ID] = r.ReceivedAt
		if emails++; emails > maxThreadEmails && r.ID != responseID {
			t.LeftOut++
			continue
		}
		full, err := e.Store.GetBrokerResponseByID(r.ID, p.ID)
		if err != nil {
			return Thread{}, err
		}
		if full == nil {
			return Thread{}, ErrNoReply
		}
		if r.ID == responseID {
			t.Reply.BrokerResponse = *full
		}
		t.Items = append(t.Items, ThreadItem{Kind: ThreadEmail, At: r.ReceivedAt, Email: full})
	}
	requests, err := e.Store.GetAllRequests(p.ID)
	if err != nil {
		return Thread{}, err
	}
	for _, r := range requests {
		if r.BrokerID == company {
			t.Items = append(t.Items, ThreadItem{Kind: ThreadRequest, At: r.SentAt, Status: string(r.Status)})
		}
	}
	answers, err := e.answers(p, company, received)
	if err != nil {
		return Thread{}, err
	}
	t.Items = append(t.Items, answers...)
	for i := range t.Items {
		if t.Items[i].order.IsZero() {
			t.Items[i].order = t.Items[i].At
		}
	}
	rank := func(kind string) int { return slices.Index([]string{ThreadRequest, ThreadEmail, ThreadAnswer}, kind) }
	slices.SortStableFunc(t.Items, func(a, b ThreadItem) int {
		return cmp.Or(a.order.Compare(b.order), cmp.Compare(rank(a.Kind), rank(b.Kind)))
	})
	return t, nil
}

// answers is everything that was sent to a company besides the requests.
// received is when each of its emails came in.
func (e *Env) answers(p config.NamedProfile, brokerID string, received map[int64]time.Time) ([]ThreadItem, error) {
	var out []ThreadItem
	reviews, err := e.Store.AIReviews(p.ID, "", -1)
	if err != nil {
		return nil, err
	}
	for _, r := range reviews {
		if r.BrokerID != brokerID {
			continue
		}
		a := ThreadItem{Kind: ThreadAnswer, At: r.UpdatedAt, Status: AnswerSent, ReplyID: max(r.ResponseID, 0), Text: r.Sent}
		if r.Sent == "" {
			status, _, err := e.attempt(p.ID, fmt.Sprintf("ai-reply:%s:draft:%d", brokerID, r.ResponseID))
			if err != nil {
				return nil, err
			}
			if status == "" {
				continue
			}
			a.Status, a.Text, a.Note = status, r.Draft, r.Reason
		}
		out = append(out, a)
	}

	status, answered, err := e.attempt(p.ID, "form-reply:"+brokerID)
	if err != nil {
		return nil, err
	}
	if status != "" {
		asked, err := e.Store.FormRepliesWaiting(p.ID, time.Now())
		if err != nil {
			return nil, err
		}
		a := ThreadItem{Kind: ThreadAnswer, At: asked[brokerID], Status: status, Note: "Outis asked the company to handle the request by email, not on its web form. It keeps no copy of the text."}
		a.ReplyID, _ = strconv.ParseInt(answered, 10, 64)
		if a.At.IsZero() {
			if a.order = received[a.ReplyID]; a.order.IsZero() {
				a.order = time.Now()
			}
		}
		out = append(out, a)
	}

	ids, err := e.Store.AdIDReplies(p.ID, brokerID)
	if err != nil {
		return nil, err
	}
	for _, r := range ids {
		a := ThreadItem{Kind: ThreadAnswer, At: r.SentAt, Status: AnswerSent, Note: "An advertising ID the company asked for, sent from the Replies page. Outis keeps no copy of the text."}
		if r.MessageID == "" {
			a.Status = AnswerUncertain
		}
		out = append(out, a)
	}
	return out, nil
}

// attempt is what became of an answer that was noted before it was sent, or ""
// when there was none.
func (e *Env) attempt(profileID, subject string) (status, note string, err error) {
	list, err := e.Store.GetAutomationAttempts(profileID, subject)
	if err != nil || len(list) == 0 {
		return "", "", err
	}
	last := list[len(list)-1]
	switch last.State {
	case "submitted":
		return AnswerSent, last.Note, nil
	case "progress":
		return AnswerRefused, last.Note, nil
	}
	return AnswerUncertain, last.Note, nil
}

// PlanReply is the answer to an email as it would go out.
func (e *Env) PlanReply(p config.NamedProfile, responseID int64, text string) (aireply.Reply, error) {
	if _, err := config.Reveal(e.Cfg.EmailForProfile(p).SMTP.Password); err != nil {
		return aireply.Reply{}, AsRefusal(err) // asking first and failing then would waste the person's yes
	}
	return aireply.PlanReply(e.ReplyDeps(p), p, responseID, text, time.Now())
}

// SendReply sends what PlanReply returned, if it would still return the same.
func (e *Env) SendReply(ctx context.Context, p config.NamedProfile, responseID int64, planned aireply.Reply) error {
	release, err := e.Hold(p.ID)
	if err != nil {
		return err
	}
	defer release()
	now, err := e.PlanReply(p, responseID, planned.Text)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(now, planned) {
		return Refusal{Changed, "Something about this reply changed since it was approved, so nothing was sent. Ask again."}
	}
	if err := aireply.SendReply(ctx, e.ReplyDeps(p), p, responseID, planned.Text, time.Now()); err != nil {
		return AsRefusal(err)
	}
	if err := e.noteAssistant(p.ID, responseID, "sent it"); err != nil {
		log.Printf("Warning: a reply went out, but Outis could not note that an assistant sent it: %v", err)
	}
	return nil
}

// SortReply records what a reply means, and moves the company's request with
// it. A person who sorts on the page has read the email and vouches for it. An
// assistant can't, so an unconfirmed sender stays unconfirmed.
func (e *Env) SortReply(p config.NamedProfile, responseID int64, kind string) error {
	r, err := e.Store.GetBrokerResponseByID(responseID, p.ID)
	if err != nil {
		return err
	}
	if r == nil {
		return ErrNoReply
	}
	review, err := e.Store.AIReview(responseID, p.ID)
	if err != nil {
		return err
	}
	err = e.signed(p.ID, r.BrokerID, func() error {
		err := e.Store.SetBrokerResponseType(responseID, p.ID, kind)
		if r.Unverified && e.assistant() != "" && !errors.Is(err, history.ErrBadReplyType) {
			err = errors.Join(err, e.Store.SetBrokerResponseUnverified(responseID, p.ID, true))
		}
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNoReply
	case err != nil || !openReview(review):
		return err
	}
	return e.noteAssistant(p.ID, responseID, "sorted it")
}

func openReview(r *history.AIReview) bool {
	return r != nil && slices.Contains([]string{history.AIWaiting, history.AIQueued, history.AIRetry}, r.State)
}

// LeaveReply takes a reply off the person's list without an answer. The
// company's request stays where it is.
func (e *Env) LeaveReply(p config.NamedProfile, responseID int64) error {
	review, err := e.Store.AIReview(responseID, p.ID)
	if err != nil {
		return err
	}
	if review == nil {
		r, err := e.Store.GetBrokerResponseByID(responseID, p.ID)
		if err != nil {
			return err
		}
		if r == nil {
			return ErrNoReply
		}
		review = &history.AIReview{ResponseID: r.ID, ProfileID: p.ID, BrokerID: r.BrokerID, BrokerName: r.BrokerName, Summary: "This email was left without an answer.", State: history.AIWaiting}
	}
	if openReview(review) {
		review.State = history.AILeft
		e.addAssistant(review, "left it")
		if err := e.Store.SaveAIReview(review); err != nil {
			return err
		}
	}
	return e.Store.DismissBrokerResponse(responseID, p.ID)
}

// Filing is an unmatched email and the company it will be filed under.
type Filing struct {
	Email     inbox.Email
	Broker    broker.Broker
	ProfileID string // whose reply it is: who wrote to the company
	Type      inbox.ResponseType
}

// Digest identifies the whole email. It is taken over the bytes: encoded as
// text, two addresses with broken characters would look alike.
func (f Filing) Digest() string { return emailDigest(f.Email) }

func emailDigest(m inbox.Email) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q", append([]string{m.MessageID, m.From, m.FromName, m.Subject, m.Body, m.HTMLBody, m.InReplyTo,
		strconv.FormatInt(m.ReceivedAt.UnixNano(), 10)}, m.References...))))
}

// PlanFiling finds an unmatched email by its Message-ID. It changes nothing.
// inbox.ErrNoSuchReply means it is not in the unmatched list.
func (e *Env) PlanFiling(ctx context.Context, p config.NamedProfile, days int, messageID, brokerID string) (Filing, error) {
	m, err := e.openInbox(ctx, p)
	if err != nil {
		return Filing{}, err
	}
	defer func() { _ = m.Disconnect() }()
	return e.planFiling(ctx, m, p, days, messageID, brokerID)
}

func (e *Env) planFiling(ctx context.Context, m *inbox.Monitor, p config.NamedProfile, days int, messageID, brokerID string) (Filing, error) {
	b := e.Brokers.FindByID(brokerID)
	if b == nil {
		return Filing{}, Refusal{Invalid, fmt.Sprintf("unknown broker %q", brokerID)}
	}
	emails, err := m.Unmatched(ctx, e.Store, days)
	if err != nil {
		return Filing{}, err
	}
	want := history.NormalizeMessageID(messageID)
	emails = slices.DeleteFunc(emails, func(m inbox.Email) bool { return history.NormalizeMessageID(m.MessageID) != want })
	if len(emails) == 0 {
		return Filing{}, inbox.ErrNoSuchReply
	}
	// the sender picks the Message-ID, so it may not be unique
	if slices.ContainsFunc(emails, func(m inbox.Email) bool { return emailDigest(m) != emailDigest(emails[0]) }) {
		return Filing{}, Refusal{Blocked, "Different emails carry this same Message-ID, so Outis can't tell which one is meant. Delete the wrong one in your mailbox first."}
	}
	f := Filing{Email: emails[0], Broker: *b}
	f.Email.BrokerID, f.Email.BrokerName, f.Email.ManualMatch = b.ID, b.Name, true
	if f.ProfileID, err = e.Store.ResolveProfileForReply(b.ID, append([]string{f.Email.InReplyTo}, f.Email.References...)); err != nil {
		return Filing{}, err
	}
	if _, err := e.Cfg.GetProfile(f.ProfileID); err != nil && f.ProfileID == history.DefaultProfileID {
		f.ProfileID = p.ID // nobody wrote to the company yet, and there is no default profile
	}
	same, err := e.filed(f)
	if err != nil {
		return Filing{}, err
	}
	if same != nil {
		return Filing{}, Refusal{Blocked, "This company already has a reply with the same subject and time, so Outis can't store this one."}
	}
	f.Type = inbox.ClassifyResponse(&f.Email).Type
	return f, nil
}

// filed is the stored reply that counts as the same as f's email.
func (e *Env) filed(f Filing) (*history.BrokerResponse, error) {
	r, err := e.Store.FindBrokerResponseBySubject(f.ProfileID, f.Broker.ID, f.Email.Subject, f.Email.ReceivedAt)
	if r != nil && !r.ReceivedAt.Equal(f.Email.ReceivedAt) {
		return nil, err // an old row without a time
	}
	return r, err
}

// File stores the email f was planned with as the company's reply. A person
// chose the company, so the sender counts as vouched for.
func (e *Env) File(f Filing) error {
	return e.signed(f.ProfileID, f.Broker.ID, func() error {
		_, outcome, err := inbox.RecordReplyForProfile(e.Store, &f.Email, f.ProfileID, false)
		if err != nil {
			return err
		}
		if outcome != inbox.ReplyNew {
			return Refusal{Changed, "This company got a reply with the same subject and time meanwhile, so this one was not filed."}
		}
		if f.Type != inbox.ResponseSuccess && f.Type != inbox.ResponseNoData {
			return nil
		}
		// a later reclassify can't know that a person vouched for it
		r, err := e.filed(f)
		if err != nil || r == nil {
			return err
		}
		return e.Store.MarkBrokerResponseReviewed(r.ID, f.ProfileID)
	})
}

// FileReply files an unmatched email under a company at once, and archives it
// if the settings say so. It is for a person who has the email in front of
// them; anyone else shows them PlanFiling's first.
func (e *Env) FileReply(ctx context.Context, p config.NamedProfile, days int, messageID, brokerID string) (inbox.ResponseType, error) {
	m, err := e.openInbox(ctx, p)
	if err != nil {
		return "", err
	}
	defer func() { _ = m.Disconnect() }()
	f, err := e.planFiling(ctx, m, p, days, messageID, brokerID)
	if err != nil {
		return "", err
	}
	if err := e.File(f); err != nil {
		return "", err
	}
	if cfg := e.Cfg.InboxForProfile(p); cfg.AutoArchive && f.Email.UID > 0 {
		err := m.EnsureFolderExists(cfg.ArchiveFolder)
		if err == nil {
			err = m.ArchiveEmails([]uint32{f.Email.UID}, cfg.ArchiveFolder)
		}
		if err != nil {
			log.Printf("Warning: could not archive the attached reply: %v", err)
		}
	}
	return f.Type, nil
}

// assistant is the name of the program that acts for the person, or "" when
// the person clicks.
func (e *Env) assistant() string {
	name, ok := strings.CutPrefix(e.By, "mcp:")
	switch {
	case !ok:
		return ""
	case name == "":
		return "unnamed"
	}
	return name
}

// signed runs act and, when that moved the company's request for an assistant,
// puts the assistant's name on it.
func (e *Env) signed(profileID, brokerID string, act func() error) error {
	if e.assistant() == "" {
		return act()
	}
	before, err := e.latestRequest(profileID, brokerID)
	if err != nil {
		return err
	}
	err = act()
	after, readErr := e.latestRequest(profileID, brokerID)
	if readErr != nil || after.PipelineStatus == before.PipelineStatus && after.PipelineActor == before.PipelineActor || after.PipelineStatus == history.PipelineUnconfirmed {
		return errors.Join(err, readErr)
	}
	return errors.Join(err, e.Store.UpdatePipelineStatusBy(profileID, brokerID, after.PipelineStatus, e.By))
}

func (e *Env) latestRequest(profileID, brokerID string) (history.Record, error) {
	all, err := e.Store.LatestRequests(profileID)
	if i := slices.IndexFunc(all, func(r history.Record) bool { return r.BrokerID == brokerID }); i >= 0 {
		return all[i], err
	}
	return history.Record{}, err
}

// noteAssistant says in the list of decisions that an assistant did it, which
// has no field for who acted.
func (e *Env) noteAssistant(profileID string, responseID int64, did string) error {
	if e.assistant() == "" {
		return nil
	}
	r, err := e.Store.AIReview(responseID, profileID)
	if err != nil || r == nil {
		return err
	}
	e.addAssistant(r, did)
	return e.Store.SaveAIReview(r)
}

func (e *Env) addAssistant(r *history.AIReview, did string) {
	if name := e.assistant(); name != "" {
		r.Reason = strings.TrimSpace(strings.Replace(r.Reason, "You sorted it yourself.", "", 1) + " An AI assistant (" + name + ") " + did + " for you.")
	}
}
