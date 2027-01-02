// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/evidence"
	"github.com/justinjdev/outis/internal/history"
)

// The groups a company can be in, by who has to act next.
const (
	GroupYou     = "you"
	GroupWaiting = "waiting"
	GroupNew     = "new"
	GroupGone    = "gone"
)

// The groups of a profile outside the United States: the rows its home page
// shows. A company just written to is in none until it reacts.
const (
	LedgerWaiting  = "awaiting_response"
	LedgerGone     = "confirmed"
	LedgerRejected = "rejected"
	LedgerNoData   = "no_data_held"
	LedgerAction   = "action_needed"
)

const (
	NoteDay        = "January 2" // how a note names a day
	NoteForm       = "Sent you to a web form"
	noteRead       = "Sent a reply for you to read"
	noteFormSent   = "You sent its form"
	noteLinkOpened = "You confirmed your request, now it has to answer"

	noteConfirm = "Wants you to confirm by email"

	// answerTime is how long a letter Outis or the person sent keeps a company
	// from needing them. The law gives a company 60 days for an appeal.
	answerTime = 60 * 24 * time.Hour
)

// Company is where one company stands. Href is the page to act on it, empty
// when there is nothing to do.
type Company struct {
	ID, Name, Note, Href string
	Sites                int
}

// Group is every company that stands the same way.
type Group struct {
	ID, Title string
	Companies []Company
}

// SetupStep is something still missing. Page is the page it has to be done on,
// empty when it can be done in the chat too.
type SetupStep struct {
	ID, Text, Page string
	Optional       bool
}

// Overview is where a profile stands. Groups are all of those its home page
// has, in the order they are shown, or none before setup.
type Overview struct {
	Setup  []SetupStep
	Groups []Group

	Written    int  // companies with any request
	GoneSites  int  // websites of the companies that let go
	Letters    int  // people-search companies a letter can go to now
	Unwritten  int  // other companies nobody wrote to, and no automatic run will
	Elsewhere  int  // companies outside the groups that need the person
	Forms      int  // companies that only take a web form and were not sent it
	ReplyWaits bool // a reply that was read for the person waits for their decision
}

// In is the group with this id.
func (o Overview) In(id string) Group {
	if i := slices.IndexFunc(o.Groups, func(g Group) bool { return g.ID == id }); i >= 0 {
		return o.Groups[i]
	}
	return Group{ID: id}
}

// SetupLeft is what p still has to set up. Letters can go out once only
// optional steps are left.
func (e *Env) SetupLeft(p config.NamedProfile) []SetupStep {
	var left []SetupStep
	if e.Cfg == nil || p.FirstName == "" {
		left = append(left, SetupStep{ID: "profile", Text: "Enter your details, which the letters need."})
	}
	if e.Cfg != nil && e.Cfg.PassphraseProtected && !config.PassphraseUnlocked() {
		left = append(left, SetupStep{ID: "unlock", Text: "Enter your passphrase, which protects your mail password.", Page: "unlock"})
	}
	if e.Cfg == nil || !e.Cfg.IsManualSend() && !e.Cfg.EmailForProfile(p).Configured() {
		left = append(left, SetupStep{ID: "mail", Text: "Connect the email account the letters are sent from.", Page: "mail"})
	}
	if e.Cfg != nil && p.FirstName != "" && e.Cfg.NeedsCountry(p.Profile) {
		left = append(left, SetupStep{ID: "country", Text: "Say where you live, so the letters cite the right law.", Page: "settings"})
	}
	if e.Cfg != nil && p.FirstName != "" && LettersBlock(e.Cfg, p) == "law" {
		left = append(left, SetupStep{ID: "law", Text: "Choose the letter for your state. The current one cites another state's law."})
	}
	if e.Cfg != nil && e.Cfg.IsManualSend() {
		left = append(left, SetupStep{ID: "manual", Text: "Outis is set to let you send every letter yourself. For Outis to send them, connect an email account.", Page: "mail"})
	} else if e.Cfg != nil && e.Cfg.Options.DryRun {
		left = append(left, SetupStep{ID: "dryrun", Text: "Turn off the test run (options.dry_run), which sends nothing."})
	}
	if e.Cfg == nil || !e.Cfg.InboxForProfile(p).Enabled {
		left = append(left, SetupStep{ID: "mailbox", Text: "Connect your mailbox, so Outis can read the replies.", Page: "settings", Optional: true})
	}
	return left
}

// Overview sorts every company that applies to p by where it stands. The
// operators come first in every group. Without the history everyone would look
// unwritten, so an error reading it is returned.
func (e *Env) Overview(p config.NamedProfile, now time.Time) (Overview, error) {
	o := Overview{Setup: e.SetupLeft(p)}
	if e.Cfg == nil || !e.Cfg.HasProfile() {
		return o, nil
	}
	rows, err := e.OperatorRows(p.ID)
	if err != nil {
		return o, err
	}
	others, err := e.EveryoneRows(p.ID)
	if err != nil {
		return o, err
	}
	rows = append(rows, others...)
	requests, err := e.LatestRequests(p.ID)
	if err != nil {
		return o, err
	}
	o.Written = len(requests)
	formOnly, _, err := e.FormRows(p)
	if err != nil {
		return o, err
	}
	for _, b := range formOnly {
		if FormSettled(requests[b.ID]) {
			rows = append(rows, b)
		} else {
			o.Forms++
		}
	}
	adIDForms, _, err := e.AdIDFormRows(p)
	if err != nil {
		return o, err
	}
	for _, b := range adIDForms {
		if FormSettled(requests[b.ID]) {
			rows = append(rows, b)
		}
	}
	h, err := e.replyState(p.ID, now)
	if err != nil {
		return o, err
	}
	for id, r := range h.answered {
		if r.State == history.AIWaiting {
			o.ReplyWaits = true
			h.notes[id] = r.Summary // so one outside the groups counts as Elsewhere
		}
	}

	o.Groups = []Group{{ID: GroupYou, Title: "Needs you"}, {ID: GroupWaiting, Title: "Waiting for an answer"}, {ID: GroupNew, Title: "Not asked yet"}, {ID: GroupGone, Title: "Can’t see you"}}
	seen := map[string]bool{}
	for _, b := range rows {
		seen[b.ID] = true
		group, note, href := h.place(b, requests[b.ID], now)
		sites := 1 + len(b.AlsoCovers)
		if group == GroupGone {
			o.GoneSites += sites
		} else if InUS(p) && CanWrite(b) && slices.Contains(broker.OperatorIDs, b.ID) {
			o.Letters++
		}
		g := &o.Groups[slices.IndexFunc(o.Groups, func(g Group) bool { return g.ID == group })]
		g.Companies = append(g.Companies, Company{ID: b.ID, Name: b.Name, Note: note, Href: href, Sites: sites})
	}
	if !InUS(p) {
		if o.Groups, err = e.Ledger(p.ID); err != nil {
			return o, err
		}
		o.GoneSites, seen = 0, map[string]bool{}
		for _, c := range o.In(LedgerAction).Companies {
			seen[c.ID] = true
		}
	}
	for id := range h.notes {
		if !seen[id] {
			o.Elsewhere++
		}
	}
	if !e.Cfg.Schedule.SendsFor(p.ID) {
		for _, b := range others {
			if !Written(b) {
				o.Unwritten++
			}
		}
	}
	return o, nil
}

// Ledger is where the companies stand that reacted, as the home page outside the
// United States counts them. Something to do is listed once for each thing. With
// an error the groups are there, but empty.
func (e *Env) Ledger(profileID string) ([]Group, error) {
	groups := []Group{{ID: LedgerWaiting, Title: "Waiting for Reply"}, {ID: LedgerGone, Title: "Removal Confirmed"}, {ID: LedgerRejected, Title: "Request Rejected"}, {ID: LedgerNoData, Title: "No data held"}, {ID: LedgerAction, Title: "Action Needed"}}
	if e.Store == nil {
		return groups, nil
	}
	latest, err := e.Store.LatestRequests(profileID)
	if err != nil {
		return groups, err
	}
	items, err := e.Store.GetActionItems(profileID)
	if err != nil {
		return groups, err
	}
	add := func(group, id, name, note, href string) {
		sites := 1
		if b := e.Brokers.FindByID(id); b != nil {
			name, sites = b.Name, 1+len(b.AlsoCovers)
		}
		g := &groups[slices.IndexFunc(groups, func(g Group) bool { return g.ID == group })]
		g.Companies = append(g.Companies, Company{ID: id, Name: name, Note: note, Href: href, Sites: sites})
	}
	for _, r := range latest {
		href := "/pipeline?status=" + string(r.PipelineStatus)
		switch r.PipelineStatus {
		case history.PipelineAwaitingResponse:
			add(LedgerWaiting, r.BrokerID, r.BrokerName, "Asked "+r.SentAt.Format(NoteDay), href)
		case history.PipelineFormFilled:
			add(LedgerWaiting, r.BrokerID, r.BrokerName, noteFormSent, href)
		case history.PipelineLinkOpened:
			add(LedgerWaiting, r.BrokerID, r.BrokerName, noteLinkOpened, href)
		case history.PipelineConfirmed:
			add(LedgerGone, r.BrokerID, r.BrokerName, "Confirmed", href)
		case history.PipelineRejected:
			add(LedgerRejected, r.BrokerID, r.BrokerName, "It said no", href)
		case history.PipelineNoData:
			add(LedgerNoData, r.BrokerID, r.BrokerName, "Says it has nothing on you", href)
		}
	}
	for _, r := range items.Reviews {
		add(LedgerAction, r.BrokerID, r.BrokerName, noteRead, "/tasks")
	}
	for _, f := range items.Forms {
		add(LedgerAction, f.BrokerID, f.BrokerName, NoteForm, "/tasks")
	}
	for _, c := range items.Confirms {
		add(LedgerAction, c.BrokerID, c.BrokerName, noteConfirm, "/tasks")
	}
	for _, t := range items.Tasks {
		add(LedgerAction, t.BrokerID, t.BrokerName, taskNote(t), "/tasks")
	}
	return groups, nil
}

// replyState is what the replies say about each company, by its ID.
type replyState struct {
	confirmed map[string]time.Time        // when it said the data is deleted
	notes     map[string]string           // what the person has to do
	asked     map[string]time.Time        // asked to handle it by email instead of its form
	linked    map[string]bool             // its form is known, and so in notes while it is open
	answered  map[string]history.AIReview // the decision that changes where it stands
}

func (e *Env) replyState(profileID string, now time.Time) (replyState, error) {
	h := replyState{confirmed: map[string]time.Time{}, notes: map[string]string{}, linked: map[string]bool{}, answered: map[string]history.AIReview{}}
	if e.Store == nil {
		return h, nil
	}
	replies, err := e.Store.GetBrokerResponses(profileID, "success", false, -1)
	if err != nil {
		return h, err
	}
	for _, r := range replies {
		if r.ReceivedAt.After(h.confirmed[r.BrokerID]) {
			h.confirmed[r.BrokerID] = r.ReceivedAt
		}
	}
	items, err := e.Store.GetActionItems(profileID)
	if err != nil {
		return h, err
	}
	h.notes = openActions(items)
	if h.asked, err = e.Store.FormRepliesWaiting(profileID, now); err != nil {
		return h, err
	}
	forms, err := e.Store.GetFormsWithStatus(profileID)
	if err != nil {
		return h, err
	}
	for _, f := range forms {
		h.linked[f.BrokerID] = true
	}
	reviews, err := e.Store.AIReviews(profileID, "", -1)
	if err != nil {
		return h, err
	}
	for _, r := range reviews { // newest first: one that waits for the person, else the last answered or left
		have, ok := h.answered[r.BrokerID]
		switch r.State {
		case history.AIWaiting:
			if have.State != history.AIWaiting {
				h.answered[r.BrokerID] = r
			}
		case history.AISent, history.AILeft:
			if !ok {
				h.answered[r.BrokerID] = r
			}
		}
	}
	return h, nil
}

// openActions says, per company, what the person has to do.
func openActions(a history.ActionItems) map[string]string {
	notes := map[string]string{}
	for _, r := range a.Reviews {
		notes[r.BrokerID] = noteRead
	}
	for _, f := range a.Forms {
		notes[f.BrokerID] = NoteForm
	}
	for _, c := range a.Confirms {
		notes[c.BrokerID] = noteConfirm
	}
	for _, t := range a.Tasks {
		notes[t.BrokerID] = taskNote(t)
	}
	return notes
}

func taskNote(t history.PendingTask) string {
	switch t.TaskType {
	case history.TaskConfirm:
		return noteConfirm
	case history.TaskReview:
		return "Needs a decision from you"
	}
	return NoteForm
}

// place puts one company in a group. req is its latest request, nil for none.
func (h replyState) place(b BrokerWithStatus, req *history.Record, now time.Time) (group, note, href string) {
	group, note, href = Standing(b, req, h.notes[b.ID], h.confirmed[b.ID], now)
	if _, asked := h.asked[b.ID]; group == GroupWaiting && asked {
		note = "Asked to do it by email. " + note
	} else if group == GroupWaiting && req.PipelineStatus == history.PipelineFormRequired && !h.linked[b.ID] {
		group, note, href = GroupYou, NoteForm, "/pipeline?status=form_required" // it gave no link
	}
	review, ok := h.answered[b.ID]
	if !ok || review.State != history.AIWaiting && (h.notes[b.ID] != "" || b.ListedAgain) {
		return group, note, href
	}
	switch {
	case review.State == history.AIWaiting:
		if note = review.Summary; note == "" {
			note = noteRead
		}
		return GroupYou, note, "/replies#r" + strconv.FormatInt(review.ResponseID, 10)
	case group != GroupYou || req == nil || review.UpdatedAt.Before(req.SentAt):
	case review.State == history.AISent && now.Sub(review.UpdatedAt) < answerTime:
		return GroupWaiting, answerSent(review.Letter) + " " + review.UpdatedAt.Format(NoteDay), ""
	case review.State == history.AILeft && req.PipelineStatus == history.PipelineRejected:
		return GroupWaiting, "It said no, and you left it", ""
	}
	return group, note, href
}

func answerSent(letter string) string {
	switch letter {
	case aireply.LetterDetails:
		return "Sent the details it asked for"
	case aireply.LetterAppeal:
		return "Appealed"
	case aireply.LetterOverdue:
		return "Reminded it of the deadline"
	}
	return "You answered"
}

// Standing places one company. req is its latest request, nil when there is
// none; confirmed is when its answer arrived, zero when unknown.
func Standing(b BrokerWithStatus, req *history.Record, action string, confirmed, now time.Time) (group, note, href string) {
	stage := history.PipelineStatus("")
	if req != nil {
		stage = req.PipelineStatus
	}
	again := ""
	if CanWrite(b) {
		again = "/letters"
	}
	switch {
	case b.ListedAgain:
		return GroupYou, "Listed you again", again
	case stage == history.PipelineConfirmed && confirmed.IsZero():
		return GroupGone, "Confirmed", ""
	case stage == history.PipelineConfirmed:
		return GroupGone, "Confirmed " + confirmed.Format(NoteDay), ""
	case stage == history.PipelineNoData:
		return GroupGone, "Says it has nothing on you", ""
	case action != "":
		return GroupYou, action, "/tasks"
	case stage == history.PipelineRejected:
		return GroupYou, "It said no", "/pipeline?status=rejected"
	case req == nil && b.Excluded:
		return GroupNew, "Left out in Settings", "/settings"
	case req == nil && strings.TrimSpace(b.Email) == "":
		return GroupNew, "No working email address", ""
	case req == nil:
		return GroupNew, "Letter not sent yet", again
	case req.Status == history.StatusFailed || stage == history.PipelineFailed:
		return GroupNew, "The last letter did not arrive", again
	case req.Status == history.StatusUnconfirmed:
		return GroupYou, "The letter may not have gone out. Check your Sent mail", "/history"
	}
	if stage == history.PipelineLinkOpened {
		return GroupWaiting, noteLinkOpened, ""
	}
	if stage == history.PipelineFormFilled && req.Template != history.MethodForm {
		return GroupWaiting, noteFormSent, "" // SentAt is the day of the letter, not of the form
	}
	if req.Template == history.MethodForm {
		return GroupWaiting, "You sent its form " + req.SentAt.Format(NoteDay), ""
	}
	if _, ok := config.LookupStateLaw(req.Template); ok { // a deadline these laws set; other letters only ask
		due := evidence.DeadlineFor(req.Template, req.SentAt)
		if now.After(due) {
			return GroupYou, "No answer by " + due.Format(NoteDay), again
		}
		return GroupWaiting, "Must answer by " + due.Format(NoteDay), ""
	}
	return GroupWaiting, "Asked " + req.SentAt.Format(NoteDay), ""
}
