// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"cmp"
	"fmt"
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
	eyeSegGap  = 8.0
	answerForm = "Sent you to a web form"
)

// homeCompany is one operator's line on Home. Href is where to act on it.
type homeCompany struct {
	Name, Note, Href string
	Sites            int
	group            string
}

type homeGroup struct {
	ID, Title string
	Companies []homeCompany
}

// eyeSegment is one company's part of the eye.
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

// standing places one operator. req is its latest request, nil when there is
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
	switch req.Template {
	case "tdpsa", "ccpa", "cpa": // a deadline these laws set; other letters only ask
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

// eye draws the companies as a ring, the ones that let go first so the dark
// part grows as one piece.
func eye(companies []homeCompany) []eyeSegment {
	order := []string{groupGone, groupYou, groupWaiting, groupNew}
	sorted := slices.Clone(companies)
	slices.SortStableFunc(sorted, func(a, b homeCompany) int {
		return cmp.Compare(slices.Index(order, a.group), slices.Index(order, b.group))
	})
	around := 2 * math.Pi * eyeRadius
	step := 1 / float64(len(sorted))
	segments := make([]eyeSegment, len(sorted))
	for i, c := range sorted {
		length := around*step - eyeSegGap
		segments[i] = eyeSegment{
			Class: eyeClass[c.group],
			Dash:  fmt.Sprintf("%.2f %.2f", length, around-length),
			Turn:  fmt.Sprintf("rotate(%.2f 200 200)", float64(i)*360*step-90),
		}
	}
	return segments
}

// homeData is what Home shows a US profile, or nil when no operator applies
// and the general overview has to do.
func (s *Server) homeData(p config.NamedProfile, now time.Time) (map[string]any, error) {
	if !inUS(p) {
		return nil, nil
	}
	rows, err := s.operatorRows(p.ID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	requests := map[string]*history.Record{}
	confirmed := map[string]time.Time{}
	var actions history.ActionItems
	var askedByEmail map[string]time.Time
	linked := map[string]bool{} // companies whose form is known, and so in actions while it is open
	if store := s.historyStore; store != nil {
		latest, err := store.LatestRequests(p.ID)
		if err != nil {
			return nil, err
		}
		for i := range latest {
			requests[latest[i].BrokerID] = &latest[i]
		}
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
		forms, err := store.GetFormsWithStatus(p.ID)
		if err != nil {
			return nil, err
		}
		for _, f := range forms {
			linked[f.BrokerID] = true
		}
	}
	notes := openActions(actions)

	groups := []homeGroup{{ID: groupYou, Title: "Needs you"}, {ID: groupWaiting, Title: "Waiting for an answer"}, {ID: groupNew, Title: "Not asked yet"}, {ID: groupGone, Title: "Can’t see you"}}
	var companies []homeCompany
	var letters, goneSites int
	for _, b := range rows {
		req := requests[b.ID]
		group, note, href := standing(b, req, notes[b.ID], confirmed[b.ID], now)
		if _, asked := askedByEmail[b.ID]; group == groupWaiting && asked {
			note = "Asked to do it by email. " + note
		} else if group == groupWaiting && req.PipelineStatus == history.PipelineFormRequired && !linked[b.ID] {
			group, note, href = groupYou, answerForm, "/pipeline?status=form_required" // it gave no link
		}
		c := homeCompany{Name: b.Name, Note: note, Href: href, Sites: 1 + len(b.AlsoCovers), group: group}
		companies = append(companies, c)
		if group == groupGone {
			goneSites += c.Sites
		} else if canWrite(b) {
			letters++
		}
		i := slices.IndexFunc(groups, func(g homeGroup) bool { return g.ID == group })
		groups[i].Companies = append(groups[i].Companies, c)
	}

	// the long broker list is reached from here, with whatever it needs
	others := 0
	for id := range notes {
		if !slices.Contains(broker.OperatorIDs, id) {
			others++
		}
	}
	needYou, gone := len(groups[0].Companies), len(groups[3].Companies)
	left := len(companies) - gone

	headline := countWord(left) + plural(left, " company", " companies") + " may still see you"
	if left == 0 {
		headline = "You’re nobody to them now"
	}
	const goesDark = " Each time one does, its part of the eye goes dark."
	lead := "None have confirmed that you’re gone yet." + goesDark
	switch {
	case left == 0:
		lead = "Every company here says your details are gone. If one lists you again, its part of the eye opens."
	case gone > 0:
		lead = countWord(gone) + plural(gone, " has", " have") + " confirmed you’re gone, from " + fmt.Sprint(goneSites) + plural(goneSites, " website.", " websites.") + goesDark
	case len(groups[2].Companies) == len(companies):
		lead = "They run most of the big people-search sites. Ask each one to delete you. Each time one confirms, its part of the eye goes dark."
	}
	return map[string]any{
		"Title": "Home", "Headline": headline, "Lead": lead, "Left": left, "Eye": eye(companies),
		"EyeLabel": fmt.Sprintf("An eye with %d parts, one for each company. %d %s dark.", len(companies), gone, plural(gone, "is", "are")),
		"Groups":   slices.DeleteFunc(groups, func(g homeGroup) bool { return len(g.Companies) == 0 }),
		"NeedYou":  needYou, "Letters": letters, "Others": others, "Brokers": s.brokerTotal(),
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
