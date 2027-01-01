// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/adidreply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
)

const (
	// maxAge keeps the first run after switching it on from answering old mail.
	maxAge      = 30 * 24 * time.Hour
	maxTries    = 3
	maxFailures = 3 // in a row mean the service or the account is at fault
	sendTimeout = 30 * time.Second

	// The law gives 45 days from receipt, and one extension of 45.
	overdueAfter         = 50 * 24 * time.Hour
	overdueAfterExtended = 95 * 24 * time.Hour

	// afterAnswer is how long the deadline letter waits once the person wrote.
	afterAnswer = 14 * 24 * time.Hour
	// holdAfterAnswer is how long the company then has before the whole request
	// may go again: as long as after the request itself.
	holdAfterAnswer = 31 * 24 * time.Hour

	// Claude gave up on these emails, so nobody knows what they say.
	summaryNoText     = "The email has no text of its own."
	summaryUnreadable = "Claude could not read this reply."

	// ActionOverdue marks the timer's own letter in the list of decisions. It
	// answers no reply, so its row has the request's ID, negative.
	ActionOverdue = "overdue"
)

// Deps is what a run works with.
type Deps struct {
	Cfg     *config.Config
	Store   *history.Store
	Brokers []broker.Broker
	Asker   Asker
	Sender  email.Sender
}

// Report says what a run did, with company names.
type Report struct {
	Read    int
	Sent    []string
	Waiting []string
	Limit   bool // the monthly limit stopped it
}

// state is what a run knows about one profile.
type state struct {
	Deps
	p         config.NamedProfile
	now       time.Time
	requests  map[string]history.Record
	responses []history.BrokerResponse // oldest first, without bodies
	taken     map[string][]string
	formReply map[string]bool
}

func load(d Deps, p config.NamedProfile, now time.Time) (*state, error) {
	s := &state{Deps: d, p: p, now: now, requests: map[string]history.Record{}}
	latest, err := d.Store.LatestRequests(p.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range latest {
		if r.Status == history.StatusSent {
			s.requests[r.BrokerID] = r
		}
	}
	if s.responses, err = d.Store.GetBrokerResponses(p.ID, "", false, -1); err != nil {
		return nil, err
	}
	slices.SortStableFunc(s.responses, func(a, b history.BrokerResponse) int {
		return cmp.Or(a.ReceivedAt.Compare(b.ReceivedAt), cmp.Compare(a.ID, b.ID))
	})
	if s.taken, err = d.Store.AIReplies(p.ID); err != nil {
		return nil, err
	}
	s.formReply, err = d.Store.FormReplied(p.ID)
	return s, err
}

// request is the one r answers: the company's latest, unless that went out
// after r came in.
func (s *state) request(r history.BrokerResponse) *history.Record {
	req, ok := s.requests[r.BrokerID]
	if !ok || r.ReceivedAt.Before(req.SentAt.Truncate(time.Second)) {
		return nil
	}
	return &req
}

func (s *state) unconfirmed(responseID int64) bool {
	return slices.ContainsFunc(s.responses, func(r history.BrokerResponse) bool { return r.ID == responseID && r.Sender.Unconfirmed() })
}

func (s *state) newest(brokerID string) *history.BrokerResponse {
	for i := len(s.responses) - 1; i >= 0; i-- {
		if r := &s.responses[i]; r.BrokerID == brokerID && r.ResponseType != "bounced" {
			return r
		}
	}
	return nil
}

// automatic counts the replies a company got without the person.
func (s *state) automatic(brokerID string) int {
	n := 0
	for _, slot := range s.taken[brokerID] {
		if !strings.HasPrefix(slot, "draft:") {
			n++
		}
	}
	if s.formReply[brokerID] {
		n++
	}
	return n
}

// Run reads p's new replies, acts on them, and sends the letters that are due.
// The caller holds the cycle lock.
func Run(ctx context.Context, d Deps, p config.NamedProfile, now time.Time) (Report, error) {
	var rep Report
	if !d.Cfg.AIReplies.Active() {
		return rep, nil
	}
	s, err := load(d, p, now)
	if err != nil {
		return rep, err
	}
	readErr := s.read(ctx, &rep)
	// what the replies said decides which letters are still due
	if s, err = load(d, p, now); err != nil {
		return rep, errors.Join(readErr, err)
	}
	return rep, errors.Join(readErr, s.sendLetters(ctx, &rep))
}

func monthStart(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
}

// Spent is what reading replies cost this calendar month, in US dollars.
func Spent(store *history.Store, now time.Time) (float64, error) {
	return store.AISpentSince(monthStart(now))
}

func (s *state) read(ctx context.Context, rep *Report) error {
	var errs []error
	for _, r := range s.responses {
		if r.Reviewed || r.ResponseType == "bounced" || s.now.Sub(r.ReceivedAt) > maxAge {
			continue
		}
		review, err := s.Store.AIReview(r.ID, s.p.ID)
		if err != nil {
			return err
		}
		if review != nil && review.State != history.AIRetry {
			continue
		}
		if ctx.Err() != nil || len(errs) == maxFailures {
			break
		}
		spent, err := Spent(s.Store, s.now)
		if err != nil {
			return err
		}
		if spent >= s.Cfg.AIReplies.Limit() {
			rep.Limit = true
			break
		}
		full, err := s.Store.GetBrokerResponseByID(r.ID, s.p.ID)
		if err != nil || full == nil {
			return errors.Join(errors.New("could not read a stored reply"), err)
		}
		if review == nil {
			review = &history.AIReview{ResponseID: r.ID, ProfileID: s.p.ID, BrokerID: r.BrokerID, BrokerName: r.BrokerName}
		}
		err = s.readOne(ctx, *full, review)
		if IsKeyError(err) {
			return fmt.Errorf("Claude refused your API key or its account: %w", err) //nolint:staticcheck // starts with a name and is shown to the person
		}
		if ctx.Err() != nil && review.State == "" {
			break // stopped half way: nothing is held against this reply
		}
		if saveErr := s.Store.SaveAIReview(review); saveErr != nil {
			return saveErr
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.BrokerName, err))
		} else {
			rep.Read++
		}
		if review.State == history.AIWaiting {
			rep.Waiting = append(rep.Waiting, r.BrokerName)
		}
	}
	return errors.Join(errs...)
}

// readOne fills review in with the decision and records what the reply says.
func (s *state) readOne(ctx context.Context, r history.BrokerResponse, review *history.AIReview) error {
	// only a mail that DMARC doesn't call forged, and that the simple rules took
	// for no more than this either
	mayWait := !r.Unverified && r.Sender == history.SenderUnconfirmed && (r.ResponseType == "pending" || r.ResponseType == "unknown")
	r.Unverified = r.Unverified || r.Sender.Unconfirmed() // a final answer alone is held when it comes in
	req := s.request(r)
	date := "unknown"
	if req != nil {
		review.RequestID, date = req.ID, req.SentAt.Format("January 2, 2006")
	}
	text := Hide(s.p.Profile, Clean(r.EmailBody))
	if strings.TrimSpace(text) == "" {
		review.State, review.Action = history.AIWaiting, ActionYou
		review.Summary, review.Reason = summaryNoText, "The answer may be in an attachment or a picture."
		return nil
	}
	a, usage, err := s.Asker.Ask(ctx, Question{Company: r.BrokerName, Subject: Hide(s.p.Profile, r.EmailSubject), Text: text, RequestDate: date, Allowed: allowedKinds(s.Cfg)})
	review.InputTokens += usage.Input + usage.CacheRead + usage.CacheWrite
	review.OutputTokens += usage.Output
	review.Cost += usage.Cost()
	if err != nil {
		if IsKeyError(err) || ctx.Err() != nil {
			return err
		}
		review.Tries++
		review.State = history.AIRetry
		if review.Tries >= maxTries {
			review.State, review.Action = history.AIWaiting, ActionYou
			review.Summary, review.Reason = summaryUnreadable, "It was tried three times."
		}
		return err
	}
	review.Tries++
	c := Case{Cfg: s.Cfg, Profile: s.p.Profile, Answer: a, Text: text, Unverified: r.Unverified, MayWait: mayWait, Request: req, Taken: s.taken[r.BrokerID], Automatic: s.automatic(r.BrokerID)}
	d := Decide(c)
	fill := func(v string) string { return Fill(s.p.Profile, strings.TrimSpace(v)) }
	review.Action, review.Letter, review.Reason, review.Draft = d.Action, d.Letter, d.Reason, d.Draft
	review.Summary, review.Quote, review.Asked, review.Extension = fill(a.Summary), fill(a.Quote), a.Asked, a.Extension && !r.Unverified
	if _, err := time.Parse(time.DateOnly, a.Deadline); err == nil {
		review.Deadline = a.Deadline
	}
	return s.record(r, a, d, review, req == nil && s.requests[r.BrokerID].ID != 0)
}

// record moves the company's request to where the reply leaves it. stale means
// the person has written again since.
func (s *state) record(r history.BrokerResponse, a Answer, d Decision, review *history.AIReview, stale bool) error {
	set := func(kind string) error { return s.Store.SetBrokerResponseType(r.ID, s.p.ID, kind) }
	review.State = history.AIDone
	switch {
	case d.Action == ActionRemoved, d.Action == ActionNoData:
		kind := "success"
		if d.Action == ActionNoData {
			kind = "no_data_held"
		}
		return errors.Join(set(kind), s.Store.CloseAIReviews(s.p.ID, r.BrokerID, r.ID))
	case d.Action == ActionWait && r.Unverified: // off the person's list, and the request stays where it is
		return errors.Join(s.Store.UpdateBrokerResponseClassification(r.ID, s.p.ID, "pending", r.FormURL, r.ConfirmURL, 0.7, false), s.Store.DismissBrokerResponse(r.ID, s.p.ID))
	case d.Action == ActionWait:
		return set("pending")
	case d.Action == ActionFormOnly:
		return set("form_required")
	case stale:
		review.Reason = "You have written to it again since."
		if r.Unverified {
			return nil
		}
		return set("pending")
	case d.Letter != "":
		review.State = history.AIQueued
	default:
		review.State = history.AIWaiting
	}
	switch {
	case r.Unverified:
		return nil
	case a.Action == ActionRefused && d.Action != ActionYou:
		return set("rejected")
	case d.Letter != "", r.ResponseType == "success", r.ResponseType == "no_data_held":
		return set("pending") // the simple rules took it for final
	}
	return nil
}

// budget is how many emails may still go out today.
func (s *state) budget() (int, error) {
	used, err := s.Store.CountSentSinceProfiles(s.Cfg.MailboxProfileIDs(s.p), s.now.Add(-24*time.Hour))
	if err != nil {
		return 0, err
	}
	limit := s.Cfg.Options.DailySendLimit
	if limit <= 0 {
		limit = config.DefaultDailySendLimit
	}
	return max(0, limit-used), nil
}

func (s *state) broker(id string) (broker.Broker, bool) {
	db := broker.BrokerDatabase{Brokers: s.Brokers}
	for _, b := range db.Select(nil, nil, nil, s.Cfg.Options.ExcludedBrokers, s.Cfg.Options.ExcludedCategories) {
		if b.ID == id {
			return b.For(s.p.Country), true
		}
	}
	return broker.Broker{}, false
}

// message builds an answer to r in its thread.
func (s *state) message(b broker.Broker, r history.BrokerResponse, req *history.Record, body string) (email.Message, error) {
	to, err := adidreply.Recipient(b, r.EmailFrom)
	if err != nil {
		return email.Message{}, errors.New("it only wrote from an address that takes no answers")
	}
	m := email.Message{To: to, From: s.Cfg.EmailForProfile(s.p).From, Subject: adidreply.Subject(visible(r.EmailSubject)), Body: body, InReplyTo: r.MessageID}
	if req != nil && req.MessageID != "" { // the letter's own ID keeps the next answer matched to it
		m.References = append(m.References, req.MessageID)
	}
	if r.MessageID != "" {
		m.References = append(m.References, r.MessageID)
	}
	return m, nil
}

// errNotTaken means that another send has the slot or it could not be stored.
// This one sent nothing.
var errNotTaken = errors.New("nothing was sent, because Outis could not reserve this letter")

// send takes the slot first, so nothing can send the same letter twice. final
// is true when it must not be tried again.
func (s *state) send(ctx context.Context, brokerID, slot string, m email.Message) (final bool, err error) {
	if err := s.Store.ClaimAIReply(s.p.ID, brokerID, slot); err != nil {
		return true, fmt.Errorf("%w: %w", errNotTaken, err)
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	res := s.Sender.Send(ctx, m)
	switch {
	case res.Success:
		s.taken[brokerID] = append(s.taken[brokerID], slot)
		return true, s.Store.FinishAIReply(s.p.ID, brokerID, slot, true)
	case res.Uncertain:
		return true, fmt.Errorf("it may or may not have gone out, so check your Sent mail: %w", res.Error)
	case res.Rejected:
		return true, errors.Join(fmt.Errorf("its mail server refused the email: %w", res.Error), s.Store.FinishAIReply(s.p.ID, brokerID, slot, false))
	}
	return false, errors.Join(res.Error, s.Store.ReleaseAIReply(s.p.ID, brokerID, slot))
}

// outgoing is one letter that is due.
type outgoing struct {
	review *history.AIReview
	req    history.Record
	reply  history.BrokerResponse
	broker broker.Broker
	body   string
}

func (s *state) sendLetters(ctx context.Context, rep *Report) error {
	queued, err := s.queued(rep)
	if err != nil {
		return err
	}
	overdue, err := s.overdue(rep)
	if err != nil {
		return err
	}
	if s.Cfg.Options.DryRun || s.Cfg.IsManualSend() || !s.Cfg.EmailForProfile(s.p).Configured() {
		return nil
	}
	left, err := s.budget()
	if err != nil {
		return err
	}
	var errs []error
	for i, o := range append(queued, overdue...) {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(s.Cfg.Options.RatePause()):
			}
		}
		if ctx.Err() != nil || left == 0 || len(errs) == maxFailures {
			break
		}
		m, err := s.message(o.broker, o.reply, &o.req, o.body)
		final := true
		if err == nil {
			final, err = s.send(ctx, o.review.BrokerID, slot(o.review.Letter, &o.req), m)
		}
		switch {
		case err == nil:
			left--
			o.review.State, o.review.Sent = history.AISent, o.body
			rep.Sent = append(rep.Sent, o.review.BrokerName)
		case final:
			o.review.State, o.review.Reason = history.AIWaiting, "Outis could not send its letter: "+err.Error()+"."
			rep.Waiting = append(rep.Waiting, o.review.BrokerName)
			errs = append(errs, fmt.Errorf("%s: %w", o.review.BrokerName, err))
		default:
			errs = append(errs, fmt.Errorf("%s: %w", o.review.BrokerName, err))
			continue // still due at the next check
		}
		if err := s.Store.SaveAIReview(o.review); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

// queued lists the decided letters that still make sense. One the person no
// longer approves is offered instead, and one a newer reply overtook is dropped.
func (s *state) queued(rep *Report) ([]outgoing, error) {
	reviews, err := s.Store.AIReviews(s.p.ID, history.AIQueued, -1)
	if err != nil {
		return nil, err
	}
	var out []outgoing
	for _, r := range slices.Backward(reviews) {
		req, newest := s.requests[r.BrokerID], s.newest(r.BrokerID)
		b, known := s.broker(r.BrokerID)
		body := letterText(r.Letter, s.p.Profile, req.SentAt.Format("January 2, 2006"), r.Asked)
		switch {
		case newest == nil || newest.ID != r.ResponseID || req.ID != r.RequestID || !known:
			r.State, r.Reason = history.AIDone, "Something newer happened before its letter went out."
		case !Approved(s.Cfg, r.Letter) || s.Cfg.IsManualSend():
			r.State, r.Action, r.Draft, r.Letter = history.AIWaiting, ActionDraft, body, ""
			rep.Waiting = append(rep.Waiting, r.BrokerName)
		default:
			out = append(out, outgoing{&r, req, *newest, b, body})
			continue
		}
		if err := s.Store.SaveAIReview(&r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// answered is a company that wrote back about its latest request, and what
// Claude made of all it said.
type answered struct {
	req       history.Record
	extension bool
	waiting   bool // something about it is on the person's list
	appealed  bool
	byHand    bool // the person answered it
	lastHand  time.Time
	unsure    map[int64]bool // emails of unconfirmed senders that no person decided about
	unread    bool           // the person answered an email that Claude never read: it may hold an extension or a final answer
}

func (s *state) answered() (map[string]answered, error) {
	reviews, err := s.Store.AIReviews(s.p.ID, "", -1)
	if err != nil {
		return nil, err
	}
	out := map[string]answered{}
	for _, r := range reviews {
		req, ok := s.requests[r.BrokerID]
		if !ok || r.RequestID != req.ID || r.ResponseID < 0 {
			continue
		}
		a := out[r.BrokerID]
		a.req = req
		a.extension = a.extension || r.Extension
		a.waiting = a.waiting || r.State != history.AIDone && r.State != history.AISent && r.State != history.AILeft
		if r.Action == ActionWait && r.State == history.AIDone && s.unconfirmed(r.ResponseID) {
			if a.unsure == nil {
				a.unsure = map[int64]bool{}
			}
			a.unsure[r.ResponseID] = true
		}
		a.appealed = slices.Contains(s.taken[r.BrokerID], slot(LetterAppeal, &req))
		if slices.Contains(s.taken[r.BrokerID], draftSlot(r.ResponseID)) {
			a.byHand, a.unread = true, a.unread || r.Action == "" || r.Summary == summaryNoText || r.Summary == summaryUnreadable
			if r.UpdatedAt.After(a.lastHand) {
				a.lastHand = r.UpdatedAt
			}
		}
		out[r.BrokerID] = a
	}
	return out, nil
}

// overdue lists the deadline letters that are due. One that would answer an
// email nobody confirmed the sender of is offered to the person instead, and one
// offered once is never sent without them.
func (s *state) overdue(rep *Report) ([]outgoing, error) {
	if !Approved(s.Cfg, LetterOverdue) {
		return nil, nil
	}
	companies, err := s.answered()
	if err != nil {
		return nil, err
	}
	var out []outgoing
	for id, a := range companies {
		wait := overdueAfter
		if a.extension {
			wait = overdueAfterExtended
		}
		open := a.req.PipelineStatus == history.PipelineAwaitingResponse || a.req.PipelineStatus == history.PipelineEmailSent
		if !open || a.waiting || a.unread || a.byHand && s.now.Sub(a.lastHand) < afterAnswer || s.now.Sub(a.req.SentAt) < wait || !texasLetters(s.p.Profile, &a.req) ||
			slices.Contains(s.taken[id], slot(LetterOverdue, &a.req)) || s.automatic(id) >= maxAutomatic {
			continue
		}
		b, known := s.broker(id)
		newest := s.newest(id)
		if !known || newest == nil {
			continue
		}
		letter := outgoing{&history.AIReview{ResponseID: -a.req.ID, ProfileID: s.p.ID, BrokerID: id, BrokerName: newest.BrokerName, RequestID: a.req.ID, Action: ActionOverdue,
			Letter: LetterOverdue, Summary: "It answered, but the legal deadline passed without a final answer."}, a.req, *newest, b,
			letterText(LetterOverdue, s.p.Profile, a.req.SentAt.Format("January 2, 2006"), nil)}
		card, err := s.Store.AIReview(letter.review.ResponseID, s.p.ID)
		if err != nil {
			return nil, err
		}
		unsure := a.unsure[newest.ID]
		if card != nil && card.State != history.AIDone {
			continue // the person decides, or did
		}
		if card == nil && !unsure {
			out = append(out, letter)
			continue
		}
		reason := "Outis could not verify who sent its last email, so it did not send the deadline letter by itself."
		if !unsure { // done: something newer overtook the offer
			reason = "Outis left this letter to you before, so it does not send it by itself."
		}
		card = letter.review
		card.State, card.Letter, card.Draft, card.Reason = history.AIWaiting, "", letter.body, reason
		if err := s.Store.SaveAIReview(card); err != nil {
			return nil, err
		}
		rep.Waiting = append(rep.Waiting, card.BrokerName)
	}
	slices.SortFunc(out, func(a, b outgoing) int { return a.req.SentAt.Compare(b.req.SentAt) })
	return out, nil
}

// Holding lists the companies an automatic run must not send the whole request
// to again: they answered it, so the deadline letter or the appeal's 60 days
// come first. So does a conversation the person is having, in any state and
// with AI replies off too.
func Holding(cfg *config.Config, store *history.Store, p config.NamedProfile, now time.Time) ([]string, error) {
	s, err := load(Deps{Cfg: cfg, Store: store}, p, now)
	if err != nil {
		return nil, err
	}
	companies, err := s.answered()
	if err != nil {
		return nil, err
	}
	var out []string
	for id, a := range companies {
		open := !slices.Contains([]history.PipelineStatus{history.PipelineConfirmed, history.PipelineNoData, history.PipelineFailed}, a.req.PipelineStatus)
		letterDue := cfg.AIReplies.Active() && texasLetters(p.Profile, &a.req) && (Approved(cfg, LetterOverdue) || a.appealed)
		lawful := now.Sub(a.req.SentAt) < overdueAfterExtended && (letterDue || a.byHand)
		if open && (lawful || a.byHand && now.Sub(a.lastHand) < holdAfterAnswer) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

// MayRemind reports whether the person lets Outis send the deadline letter
// about req once it is due.
func MayRemind(cfg *config.Config, p config.NamedProfile, req history.Record) bool {
	return cfg.AIReplies.Active() && Approved(cfg, LetterOverdue) && texasLetters(p.Profile, &req)
}

// SendDraft sends what the person approved by clicking, once.
func SendDraft(ctx context.Context, d Deps, p config.NamedProfile, review history.AIReview, text string, now time.Time) error {
	if review.State != history.AIWaiting {
		return errors.New("this reply is no longer waiting for you")
	}
	return SendReply(ctx, d, p, review.ResponseID, text, now)
}

// NotifyDaily emails the person, at most once a day, when something new waits
// for them. It reports whether it did.
func NotifyDaily(ctx context.Context, d Deps, p config.NamedProfile, now time.Time) (bool, error) {
	from, to := d.Cfg.EmailForProfile(p), cmp.Or(d.Cfg.AIReplies.DailyTo, p.Email)
	if !d.Cfg.AIReplies.Active() || d.Cfg.AIReplies.NoDailyEmail || d.Cfg.Options.DryRun || d.Cfg.IsManualSend() || !from.Configured() || to == "" {
		return false, nil
	}
	waiting, err := d.Store.AIReviews(p.ID, history.AIWaiting, -1)
	if err != nil || !slices.ContainsFunc(waiting, func(r history.AIReview) bool { return !r.Notified }) {
		return false, err
	}
	key := "ai-daily:" + now.Format(time.DateOnly)
	if d.Store.ClaimAutomationAction(p.ID, key, key) != nil {
		return false, nil // today's went out
	}
	var names []string
	for _, r := range waiting {
		if !slices.Contains(names, r.BrokerName) {
			names = append(names, r.BrokerName)
		}
	}
	subject, first := fmt.Sprintf("Outis: %d replies need you", len(waiting)), fmt.Sprintf("%d replies from data brokers are waiting for you:", len(waiting))
	if len(waiting) == 1 {
		subject, first = "Outis: 1 reply needs you", "1 reply from a data broker is waiting for you:"
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	res := d.Sender.Send(ctx, email.Message{To: to, From: from.From, Subject: subject,
		Body: first + "\n\n- " + strings.Join(names, "\n- ") + "\n\nOpen Outis to answer them. You can turn this email off in Settings, under AI replies.\n"})
	if !res.Success && !res.Uncertain {
		return false, errors.Join(res.Error, d.Store.RetryAutomationAction(p.ID, key))
	}
	return true, errors.Join(res.Error, d.Store.FinishAutomationAction(p.ID, key, "submitted", ""), d.Store.MarkAIReviewsNotified(p.ID))
}
