// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

const (
	aiReadTimeout = 2 * time.Minute // for one mailbox check; the rest waits for the next
	aiLogSize     = 100

	// How long a letter Outis or the person sent keeps a company off "Needs
	// you". The law gives a company 60 days for an appeal.
	aiAnswerTime = 60 * 24 * time.Hour
)

// holdMail makes sure no send or automatic run shares the mailbox until
// release is called. ok is false when one is under way.
func (s *Server) holdMail(profileID string) (release func(), ok bool) {
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	e := s.act()
	e.Busy = s.sendingLocked // cycleMu is already held
	release, err := e.Hold(profileID)
	return release, err == nil
}

// readReplies lets Claude read what a mailbox check from the web UI found, and
// writes what came of it above the result.
func (s *Server) readReplies(w io.Writer, r *http.Request) {
	cfg, active := s.getConfig(), s.activeProfile(r)
	if !cfg.AIReplies.Active() {
		return
	}
	say := func(kind, text string) {
		_, _ = fmt.Fprintf(w, `<div class="alert alert-%s mb-2" translate="no" lang="en">%s</div>`, kind, text)
	}
	key, err := config.Reveal(cfg.AIReplies.APIKey)
	if err != nil {
		say("warning", "Claude read nothing, because your key can’t be opened. Enter it again in Settings.")
		return
	}
	release, ok := s.holdMail(active.ID)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), aiReadTimeout)
	defer cancel()
	rep, err := s.act().ReadReplies(ctx, active, s.newAsker(key))

	if rep.Read > 0 || len(rep.Sent) > 0 {
		text := fmt.Sprintf("Claude read %d %s.", rep.Read, plural(rep.Read, "reply", "replies"))
		if len(rep.Sent) > 0 {
			text += " Answered " + template.HTMLEscapeString(strings.Join(rep.Sent, ", ")) + "."
		}
		if n := len(rep.Waiting); n > 0 {
			text += fmt.Sprintf(` <a href="/replies" class="underline font-medium">%d %s you</a>.`, n, plural(n, "reply needs", "replies need"))
		}
		say("success", text)
	}
	if rep.Limit {
		say("warning", `Claude stopped at your monthly limit. The rest waits, or you can raise the limit in <a href="/settings#ai" class="underline">Settings</a>.`)
	}
	if err != nil {
		say("warning", "Some replies were not handled. "+template.HTMLEscapeString(err.Error()))
	}
}

// aiCard is a reply that waits for the person.
type aiCard struct {
	history.AIReview
	Text     string // the draft, or what the person made of it
	Warnings []string
	Blocked  string // why Text can't be sent as it is
	Notice   string // why the last click sent nothing
	Earlier  string // that the company already got an answer since this email
}

// aiCards is the list of them. Manual means there is no account to send from.
type aiCards struct {
	Cards  []aiCard
	Manual bool
}

func (s *Server) aiCards(p config.NamedProfile) (aiCards, error) {
	cfg := s.getConfig()
	v := aiCards{Manual: cfg.IsManualSend() || !cfg.EmailForProfile(p).Configured()}
	if s.historyStore == nil {
		return v, nil
	}
	reviews, err := s.historyStore.AIReviews(p.ID, history.AIWaiting, -1)
	for _, r := range reviews {
		c := aiCard{AIReview: r}
		if c.Earlier, err = s.earlierAnswer(r); err != nil {
			return v, err
		}
		c.show(cfg, p.Profile, r.Draft)
		v.Cards = append(v.Cards, c)
	}
	return v, err
}

func (s *Server) earlierAnswer(r history.AIReview) (string, error) {
	reply, err := s.historyStore.GetBrokerResponseByID(r.ResponseID, r.ProfileID)
	if err != nil || reply == nil { // a deadline card closes once its email is answered
		return "", err
	}
	return aireply.EarlierAnswer(s.historyStore, *reply, r.ResponseID)
}

func (c *aiCard) show(cfg *config.Config, p config.Profile, text string) {
	c.Text, c.Warnings, c.Blocked = text, nil, ""
	if text != "" {
		c.Warnings, c.Blocked = aireply.Warnings(cfg, p, text), aireply.Blocked(p, text)
	}
	if c.Earlier != "" {
		c.Warnings = append(c.Warnings, c.Earlier)
	}
}

// aiDone is a decision in the list of what was done.
type aiDone struct {
	history.AIReview
	Did string
}

// aiDid says in a few words what became of a reply.
func aiDid(r history.AIReview) string {
	switch r.State {
	case history.AIRetry:
		return "Not read yet. Outis tries again at the next check"
	case history.AIQueued:
		return "Its letter goes out at the next check"
	case history.AILeft:
		return "You left it"
	case history.AISent:
		switch r.Letter {
		case aireply.LetterDetails:
			return "Sent the details it asked for"
		case aireply.LetterAppeal:
			return "Appealed"
		case aireply.LetterOverdue:
			return "Reminded it of the deadline"
		}
		return "You answered"
	}
	switch r.Action {
	case aireply.ActionRemoved:
		return "Marked as removed"
	case aireply.ActionNoData:
		return "Marked as holding nothing on you"
	case aireply.ActionWait:
		return "Waiting for its answer"
	case aireply.ActionFormOnly:
		return "It wants its web form used"
	}
	return "Closed"
}

func (s *Server) handleReplies(w http.ResponseWriter, r *http.Request) {
	s.renderReplies(w, r, http.StatusOK, nil)
}

// renderReplies shows what needs the person and what was done. refused replaces
// its card after a click that sent nothing.
func (s *Server) renderReplies(w http.ResponseWriter, r *http.Request, code int, refused *aiCard) {
	cfg := s.getConfig()
	if cfg == nil || !cfg.HasProfile() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	store := s.store(w, "Database not available")
	if store == nil {
		return
	}
	active := s.activeProfile(r)
	cards, err := s.aiCards(active)
	if err != nil {
		http.Error(w, "Could not read the replies: "+err.Error(), http.StatusInternalServerError)
		return
	}
	reviews, err := store.AIReviews(active.ID, "", aiLogSize)
	if err != nil {
		http.Error(w, "Could not read the replies: "+err.Error(), http.StatusInternalServerError)
		return
	}
	data := map[string]any{"Title": "Answers", "On": cfg.AIReplies.Active()}
	if refused != nil {
		i := slices.IndexFunc(cards.Cards, func(c aiCard) bool { return c.ResponseID == refused.ResponseID })
		if i >= 0 {
			cards.Cards[i] = *refused
		} else { // it was answered or sorted meanwhile
			data["Refusal"] = refused.Notice
		}
	}
	var done []aiDone
	for _, r := range reviews {
		if r.State != history.AIWaiting {
			done = append(done, aiDone{r, aiDid(r)})
		}
	}
	data["AI"], data["Done"], data["LogSize"] = cards, done, aiLogSize
	if code != http.StatusOK {
		htmlStatus(w, code)
	}
	s.renderWithCSRF(w, r, "replies.html", data)
}

// aiReviewFor finds the decision in the address, for the active profile only.
func (s *Server) aiReviewFor(w http.ResponseWriter, r *http.Request) *history.AIReview {
	store := s.store(w, "Database not available")
	if store == nil {
		return nil
	}
	id, ok := urlID(r, "responseID")
	if ok {
		review, err := store.AIReview(id, s.activeProfile(r).ID)
		if err != nil {
			http.Error(w, "Could not read the reply: "+err.Error(), http.StatusInternalServerError)
			return nil
		}
		if review != nil {
			return review
		}
	}
	http.Error(w, "Reply not found", http.StatusNotFound)
	return nil
}

// handleReplySend sends the text the person approved by clicking. Text that
// brings a warning they have not seen comes back with it instead.
func (s *Server) handleReplySend(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	review := s.aiReviewFor(w, r)
	if review == nil {
		return
	}
	cfg, active := s.getConfig(), s.activeProfile(r)
	card := aiCard{AIReview: *review}
	var err error
	if card.Earlier, err = s.earlierAnswer(*review); err != nil {
		http.Error(w, "Could not read the reply: "+err.Error(), http.StatusInternalServerError)
		return
	}
	card.show(cfg, active.Profile, strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("text"), "\r\n", "\n")))
	refuse := func(why string) {
		card.Notice = "Nothing was sent. " + why
		s.renderReplies(w, r, http.StatusConflict, &card)
	}
	if slices.ContainsFunc(card.Warnings, func(warning string) bool { return !slices.Contains(r.PostForm["seen"], warning) }) {
		refuse("Read the warning first, then send it if you still want to.")
		return
	}
	release, ok := s.holdMail(active.ID)
	if !ok {
		refuse("Outis is sending other email right now. Try again in a minute.")
		return
	}
	defer release()
	if err := aireply.SendDraft(r.Context(), s.act().ReplyDeps(active), active, *review, card.Text, time.Now()); err != nil {
		card.Notice = sentence(err.Error())
		s.renderReplies(w, r, http.StatusConflict, &card)
		return
	}
	http.Redirect(w, r, "/replies", http.StatusSeeOther)
}

// sentence starts an error message like one and ends it.
func sentence(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

// handleReplyLeave takes a reply off the list without answering it.
func (s *Server) handleReplyLeave(w http.ResponseWriter, r *http.Request) {
	review := s.aiReviewFor(w, r)
	if review == nil {
		return
	}
	if review.State == history.AIWaiting {
		if err := s.act().LeaveReply(s.activeProfile(r), review.ResponseID); err != nil {
			http.Error(w, "Could not save: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, "/replies", http.StatusSeeOther)
}

// aiStandings are the decisions that change where a company stands on Home, by
// company: one that waits for the person, else the last that was answered or
// left.
func (s *Server) aiStandings(profileID string) (map[string]history.AIReview, error) {
	out := map[string]history.AIReview{}
	if s.historyStore == nil {
		return out, nil
	}
	reviews, err := s.historyStore.AIReviews(profileID, "", -1)
	if err != nil {
		return nil, err
	}
	for _, r := range reviews { // newest first
		have, ok := out[r.BrokerID]
		switch r.State {
		case history.AIWaiting:
			if have.State != history.AIWaiting {
				out[r.BrokerID] = r
			}
		case history.AISent, history.AILeft:
			if !ok {
				out[r.BrokerID] = r
			}
		}
	}
	return out, nil
}

// aiStanding is where review puts a company that otherwise stands at group.
func aiStanding(review history.AIReview, req *history.Record, now time.Time, group, note, href string) (string, string, string) {
	switch {
	case review.State == history.AIWaiting:
		what := review.Summary
		if what == "" {
			what = "Sent a reply for you to read"
		}
		return groupYou, what, "/replies#r" + strconv.FormatInt(review.ResponseID, 10)
	case group != groupYou || req == nil || review.UpdatedAt.Before(req.SentAt):
	case review.State == history.AISent && now.Sub(review.UpdatedAt) < aiAnswerTime:
		return groupWaiting, aiDid(review) + " " + review.UpdatedAt.Format(noteDay), ""
	case review.State == history.AILeft && req.PipelineStatus == history.PipelineRejected:
		return groupWaiting, "It said no, and you left it", ""
	}
	return group, note, href
}
