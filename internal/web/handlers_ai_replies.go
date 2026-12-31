// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/drumandbytes/delistd/internal/aireply"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/schedule"
)

const (
	aiReadTimeout = 2 * time.Minute // for one mailbox check; the rest waits for the next
	aiLogSize     = 100
	aiMaxLimit    = 1000 // US dollars a month

	// How long a letter Outis or the person sent keeps a company off "Needs
	// you". The law gives a company 60 days for an appeal.
	aiAnswerTime = 60 * 24 * time.Hour
)

// holdMail makes sure no send or automatic run shares the mailbox until
// release is called. ok is false when one is under way.
func (s *Server) holdMail(profileID string) (release func(), ok bool) {
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	release, locked, err := schedule.TryLock(s.dataDir)
	if err != nil || !locked {
		return nil, false
	}
	if s.cycleRunning || s.jobManager.GetActive(profileID) != nil {
		release()
		return nil, false
	}
	return release, true
}

func (s *Server) aiDeps(cfg *config.Config, p config.NamedProfile) aireply.Deps {
	from := cfg.EmailForProfile(p)
	return aireply.Deps{Cfg: cfg, Store: s.historyStore, Brokers: s.brokers().Brokers, Sender: email.NewSMTPSender(from.SMTP, from.From)}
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
	deps := s.aiDeps(cfg, active)
	deps.Asker = s.newAsker(key)
	rep, err := aireply.Run(ctx, deps, active, time.Now())
	_, dailyErr := aireply.NotifyDaily(ctx, deps, active, time.Now())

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
	if err = errors.Join(err, dailyErr); err != nil {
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
		c.show(cfg, p.Profile, r.Draft)
		v.Cards = append(v.Cards, c)
	}
	return v, err
}

func (c *aiCard) show(cfg *config.Config, p config.Profile, text string) {
	c.Text, c.Warnings, c.Blocked = text, nil, ""
	if text != "" {
		c.Warnings, c.Blocked = aireply.Warnings(cfg, p, text), aireply.Blocked(p, text)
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
	if err := aireply.SendDraft(r.Context(), s.aiDeps(cfg, active), active, *review, card.Text, time.Now()); err != nil {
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
		review.State = history.AILeft
		if err := errors.Join(s.historyStore.SaveAIReview(review), s.historyStore.DismissBrokerResponse(review.ResponseID, review.ProfileID)); err != nil {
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

// aiLetter is a fixed letter in Settings.
type aiLetter struct {
	aireply.Letter
	Text, Wording string
	On            bool
}

type aiChoice struct {
	aireply.Choice
	On bool
}

// aiSettings is the AI replies section of Settings. It never holds the key.
type aiSettings struct {
	On, HasKey, Inbox, Texas, Daily bool
	Spent, Limit, DailyTo, OwnEmail string
	Letters                         []aiLetter
	Choices                         []aiChoice
}

func (s *Server) aiSettings(cfg *config.Config, p config.NamedProfile) aiSettings {
	ai := cfg.AIReplies
	v := aiSettings{On: ai.Active(), HasKey: ai.APIKey != "", Inbox: cfg.InboxForProfile(p).Enabled, Texas: p.InTexas(), Daily: !ai.NoDailyEmail, DailyTo: ai.DailyTo, OwnEmail: p.Email,
		Limit: strconv.FormatFloat(ai.Limit(), 'f', -1, 64), Spent: "an unknown amount"}
	if s.historyStore != nil {
		if spent, err := aireply.Spent(s.historyStore, time.Now()); err == nil {
			v.Spent = fmt.Sprintf("$%.2f", spent)
		}
	}
	for _, l := range aireply.Letters {
		v.Letters = append(v.Letters, aiLetter{l, aireply.Preview(l.ID, p), aireply.Digest(l.ID), aireply.Approved(cfg, l.ID)})
	}
	for _, c := range aireply.Choices() {
		v.Choices = append(v.Choices, aiChoice{c, slices.Contains(ai.Allow, c.ID)})
	}
	return v
}

// handleSettingsAI changes the AI replies settings. A letter's approval counts
// only for the wording the page showed.
func (s *Server) handleSettingsAI(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	answer := func(msg string, ok bool) {
		s.renderSettings(w, r, map[string]any{"AIMessage": msg, "AISuccess": ok})
	}
	defer s.lockConfig()()
	cfg := s.getConfig()
	if cfg == nil || !cfg.HasProfile() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	newCfg := *cfg
	ai := &newCfg.AIReplies
	msg := ""
	switch r.PostFormValue("action") {
	case "key":
		key := strings.TrimSpace(r.PostFormValue("key"))
		if key == "" || strings.ContainsAny(key, " \t\r\n") {
			answer("Paste your key first. It is one long word that starts with sk-ant-.", false)
			return
		}
		ai.APIKey, ai.On = key, true
		msg = "Key saved. Claude reads new replies from the next mailbox check on."
	case "on":
		if ai.APIKey == "" {
			answer("Paste your key first.", false)
			return
		}
		ai.On, msg = true, "On. Claude reads new replies from the next mailbox check on."
	case "off":
		ai.On, msg = false, "Off. Nothing goes to Anthropic. Your key stays saved."
	case "forget":
		ai.On, ai.APIKey, msg = false, "", "Off, and your key is deleted from this computer."
	case "approve", "stop":
		id := r.PostFormValue("letter")
		if !slices.ContainsFunc(aireply.Letters, func(l aireply.Letter) bool { return l.ID == id }) {
			http.Error(w, "unknown letter", http.StatusBadRequest)
			return
		}
		digest := aireply.Digest(id)
		ai.Letters = slices.DeleteFunc(slices.Clone(ai.Letters), func(d string) bool { return d == digest })
		msg = "Outis no longer sends that letter by itself."
		if r.PostFormValue("action") == "approve" {
			if r.PostFormValue("wording") != digest {
				htmlStatus(w, http.StatusConflict)
				answer("The letter was not approved. Its wording changed since this page was opened. Read it again.", false)
				return
			}
			ai.Letters = append(ai.Letters, digest)
			msg = "Approved. Outis sends that letter by itself when it applies."
		}
	case "save":
		limit, err := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue("limit")), 64)
		if err != nil || !(limit >= 1 && limit <= aiMaxLimit) { // also refuses NaN
			answer("Nothing was saved. The monthly limit must be between $1 and $1000.", false)
			return
		}
		to := strings.TrimSpace(r.PostFormValue("daily_to"))
		if a, err := mail.ParseAddress(to); to != "" && (err != nil || a.Address != to) {
			answer("Nothing was saved. The place for the daily email is not an email address.", false)
			return
		}
		ai.DailyTo = to
		ai.MonthlyLimit, ai.NoDailyEmail, ai.Allow = limit, r.PostFormValue("daily") == "", nil
		for _, c := range aireply.Choices() {
			if slices.Contains(r.PostForm["allow"], c.ID) {
				ai.Allow = append(ai.Allow, c.ID)
			}
		}
		msg = "Saved."
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if err := s.saveConfig(&newCfg); err != nil {
		answer("Failed to save configuration: "+err.Error(), false)
		return
	}
	s.useConfig(&newCfg)
	answer(msg, true)
}
