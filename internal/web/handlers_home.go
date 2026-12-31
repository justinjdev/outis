// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/evidence"
	"github.com/drumandbytes/delistd/internal/history"
)

// The groups a company can be in on Home, by who has to act next. They are also
// the ids of the sections, which the CSS colors.
const (
	groupYou     = "you"
	groupWaiting = "waiting"
	groupNew     = "new"
	groupGone    = "gone"
)

const (
	noteDay    = "January 2"
	eyeRadius  = 160.0 // of the segment ring in home.html
	eyeMax     = 60    // segments; with more companies than this each stands for several
	homeRows   = 8     // companies listed in a group before "N more"
	answerForm = "Sent you to a web form"
)

// homeCompany is one company's line on Home. Href is where to act on it.
type homeCompany struct {
	Name, Note, Href string
	Sites            int
}

type homeGroup struct {
	ID, Title string
	Companies []homeCompany
	More      int // companies left off the list
	MoreHref  string
}

// eyeSegment is one part of the eye.
type eyeSegment struct{ Class, Dash, Turn string }

var eyeClass = map[string]string{groupYou: "eye-you", groupWaiting: "eye-waiting", groupNew: "eye-new", groupGone: "eye-gone"}

// openActions says, per broker, what the person has to do and where.
func openActions(a history.ActionItems) map[string]string {
	notes := map[string]string{}
	for _, r := range a.Reviews {
		notes[r.BrokerID] = "Sent a reply for you to read"
	}
	for _, f := range a.Forms {
		notes[f.BrokerID] = answerForm
	}
	for _, c := range a.Confirms {
		notes[c.BrokerID] = "Wants you to confirm by email"
	}
	for _, t := range a.Tasks {
		switch t.TaskType {
		case history.TaskConfirm:
			notes[t.BrokerID] = "Wants you to confirm by email"
		case history.TaskReview:
			notes[t.BrokerID] = "Needs a decision from you"
		default:
			notes[t.BrokerID] = answerForm
		}
	}
	return notes
}

// standing places one company. req is its latest request, nil when there is
// none; confirmed is when its answer arrived, zero when unknown.
func standing(b BrokerWithStatus, req *history.Record, action string, confirmed, now time.Time) (group, note, href string) {
	stage := history.PipelineStatus("")
	if req != nil {
		stage = req.PipelineStatus
	}
	again := ""
	if canWrite(b) {
		again = "/letters"
	}
	switch {
	case b.ListedAgain:
		return groupYou, "Listed you again", again
	case stage == history.PipelineConfirmed && confirmed.IsZero():
		return groupGone, "Confirmed", ""
	case stage == history.PipelineConfirmed:
		return groupGone, "Confirmed " + confirmed.Format(noteDay), ""
	case stage == history.PipelineNoData:
		return groupGone, "Says it has nothing on you", ""
	case action != "":
		return groupYou, action, "/tasks"
	case stage == history.PipelineRejected:
		return groupYou, "It said no", "/pipeline?status=rejected"
	case req == nil && b.Excluded:
		return groupNew, "Left out in Settings", "/settings"
	case req == nil && strings.TrimSpace(b.Email) == "":
		return groupNew, "No working email address", ""
	case req == nil:
		return groupNew, "Letter not sent yet", again
	case req.Status == history.StatusFailed || stage == history.PipelineFailed:
		return groupNew, "The last letter did not arrive", again
	case req.Status == history.StatusUnconfirmed:
		return groupYou, "The letter may not have gone out. Check your Sent mail", "/history"
	}
	if req.Template == history.MethodForm {
		return groupWaiting, "You sent its form " + req.SentAt.Format(noteDay), ""
	}
	if _, ok := config.LookupStateLaw(req.Template); ok { // a deadline these laws set; other letters only ask
		due := evidence.DeadlineFor(req.Template, req.SentAt)
		if now.After(due) {
			return groupYou, "No answer by " + due.Format(noteDay), again
		}
		return groupWaiting, "Must answer by " + due.Format(noteDay), ""
	}
	return groupWaiting, "Asked " + req.SentAt.Format(noteDay), ""
}

var smallNumbers = []string{"No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten", "Eleven", "Twelve"}

func countWord(n int) string {
	if n < len(smallNumbers) {
		return smallNumbers[n]
	}
	return fmt.Sprint(n)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// eyeOrder puts the companies that let go first, so the dark part grows as one
// piece.
var eyeOrder = []string{groupGone, groupYou, groupWaiting, groupNew}

// eye draws the companies as a ring: one segment each, or a share of eyeMax
// when there are more. A group with any company at all keeps a segment, so one
// that needs the person never disappears among hundreds.
func eye(counts map[string]int) []eyeSegment {
	total, present := 0, 0
	for _, n := range counts {
		total += n
		if n > 0 {
			present++
		}
	}
	parts := map[string]int{}
	if total <= eyeMax {
		maps.Copy(parts, counts)
	} else {
		left := eyeMax - present
		for _, g := range eyeOrder {
			if counts[g] > 0 {
				share := (eyeMax - present) * counts[g] / total
				parts[g] = 1 + share
				left -= share
			}
		}
		biggest := slices.MaxFunc(eyeOrder, func(a, b string) int { return cmp.Compare(counts[a], counts[b]) })
		parts[biggest] += left // what rounding down left over
	}
	n := min(total, eyeMax)
	around := 2 * math.Pi * eyeRadius
	step, gap := 1/float64(n), min(8, 0.3*around/float64(n))
	var segments []eyeSegment
	for _, g := range eyeOrder {
		for range parts[g] {
			length := around*step - gap
			segments = append(segments, eyeSegment{
				Class: eyeClass[g],
				Dash:  fmt.Sprintf("%.2f %.2f", length, around-length),
				Turn:  fmt.Sprintf("rotate(%.2f 200 200)", float64(len(segments))*360*step-90),
			})
		}
	}
	return segments
}

// homeData is what Home shows a US profile, or nil when no company applies and
// the general overview has to do. The operators come first in every group.
func (s *Server) homeData(p config.NamedProfile, now time.Time) (map[string]any, error) {
	if !inUS(p) {
		return nil, nil
	}
	rows, err := s.operatorRows(p.ID)
	if err != nil {
		return nil, err
	}
	others := s.everyoneRows(p.ID)
	rows = append(rows, others...)
	requests, err := s.latestRequests(p.ID)
	if err != nil {
		return nil, err
	}
	forms := 0 // companies that only take a form, and were not sent it
	formOnly, _ := s.formRows(p)
	for _, b := range formOnly {
		if formSettled(requests[b.ID]) {
			rows = append(rows, b)
		} else {
			forms++
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	confirmed := map[string]time.Time{}
	var actions history.ActionItems
	var askedByEmail map[string]time.Time
	linked := map[string]bool{} // companies whose form is known, and so in actions while it is open
	if store := s.historyStore; store != nil {
		replies, err := store.GetBrokerResponses(p.ID, "success", false, -1)
		if err != nil {
			return nil, err
		}
		for _, r := range replies {
			if r.ReceivedAt.After(confirmed[r.BrokerID]) {
				confirmed[r.BrokerID] = r.ReceivedAt
			}
		}
		if actions, err = store.GetActionItems(p.ID); err != nil {
			return nil, err
		}
		if askedByEmail, err = store.FormRepliesWaiting(p.ID, now); err != nil {
			return nil, err
		}
		answers, err := store.GetFormsWithStatus(p.ID)
		if err != nil {
			return nil, err
		}
		for _, f := range answers {
			linked[f.BrokerID] = true
		}
	}
	notes := openActions(actions)
	answered, err := s.aiStandings(p.ID)
	if err != nil {
		return nil, err
	}
	moreYou := "/tasks"
	for id, r := range answered {
		if r.State == history.AIWaiting {
			moreYou = "/replies"
			notes[id] = r.Summary // so one outside this page counts below
		}
	}

	groups := []homeGroup{
		{ID: groupYou, Title: "Needs you", MoreHref: moreYou}, {ID: groupWaiting, Title: "Waiting for an answer", MoreHref: "/brokers?status=sent"},
		{ID: groupNew, Title: "Not asked yet", MoreHref: "/brokers?status=never"}, {ID: groupGone, Title: "Can’t see you", MoreHref: "/pipeline?status=confirmed"},
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	var letters, goneSites int
	for _, b := range rows {
		seen[b.ID] = true
		req := requests[b.ID]
		group, note, href := standing(b, req, notes[b.ID], confirmed[b.ID], now)
		if _, asked := askedByEmail[b.ID]; group == groupWaiting && asked {
			note = "Asked to do it by email. " + note
		} else if group == groupWaiting && req.PipelineStatus == history.PipelineFormRequired && !linked[b.ID] {
			group, note, href = groupYou, answerForm, "/pipeline?status=form_required" // it gave no link
		}
		if review, ok := answered[b.ID]; ok && (review.State == history.AIWaiting || notes[b.ID] == "" && !b.ListedAgain) {
			group, note, href = aiStanding(review, req, now, group, note, href)
		}
		sites := 1 + len(b.AlsoCovers)
		counts[group]++
		if group == groupGone {
			goneSites += sites
		} else if canWrite(b) && slices.Contains(broker.OperatorIDs, b.ID) {
			letters++
		}
		g := &groups[slices.IndexFunc(groups, func(g homeGroup) bool { return g.ID == group })]
		if len(g.Companies) == homeRows {
			g.More++
			continue
		}
		g.Companies = append(g.Companies, homeCompany{Name: b.Name, Note: note, Href: href, Sites: sites})
	}

	// what needs the person at a company that is no longer in scope
	hidden := 0
	for id := range notes {
		if !seen[id] {
			hidden++
		}
	}
	total, needYou, gone := len(rows), counts[groupYou], counts[groupGone]
	left := total - gone
	unwritten := 0
	if cfg := s.getConfig(); !cfg.Schedule.SendsFor(p.ID) {
		for _, b := range others {
			if !written(b) {
				unwritten++
			}
		}
	}

	headline := countWord(left) + plural(left, " company", " companies") + " may still see you"
	if left == 0 {
		headline = "You’re nobody to them now"
	}
	const goesDark = " The eye goes dark as they let go."
	lead := "None have confirmed that you’re gone yet." + goesDark
	switch {
	case left == 0:
		lead = "Every company here says your details are gone. If one lists you again, the eye opens."
	case gone > 0:
		lead = countWord(gone) + plural(gone, " has", " have") + " confirmed you’re gone, from " + fmt.Sprint(goneSites) + plural(goneSites, " website.", " websites.") + goesDark
	case counts[groupNew] == total:
		lead = "They collect, share or sell personal data. Ask them to delete yours." + goesDark
	}
	label := fmt.Sprintf("An eye that goes dark as companies let you go. %d of %d have.", gone, total)
	return map[string]any{
		"Title": "Home", "Headline": headline, "Lead": lead, "Left": left, "Eye": eye(counts), "EyeLabel": label,
		"Groups":  slices.DeleteFunc(groups, func(g homeGroup) bool { return len(g.Companies) == 0 }),
		"NeedYou": needYou, "OthersHref": moreYou, "Letters": letters, "Unwritten": unwritten, "Others": hidden, "Forms": forms, "Brokers": s.brokerTotal(),
	}, nil
}

// renderHome answers with the eye and reports whether it did.
func (s *Server) renderHome(w http.ResponseWriter, r *http.Request, p config.NamedProfile) bool {
	data, err := s.homeData(p, time.Now())
	if err != nil {
		http.Error(w, "Could not read your history: "+err.Error(), http.StatusInternalServerError)
		return true
	}
	if data == nil {
		return false
	}
	s.renderWithCSRF(w, r, "home.html", data)
	return true
}
