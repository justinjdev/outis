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
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
)

// The groups are also the ids of the sections, which the CSS colors.
const (
	groupYou     = actions.GroupYou
	groupWaiting = actions.GroupWaiting
	groupNew     = actions.GroupNew
	groupGone    = actions.GroupGone
)

const (
	noteDay    = actions.NoteDay
	answerForm = actions.NoteForm
	eyeRadius  = 160.0 // of the segment ring in home.html
	eyeMax     = 60    // segments; with more companies than this each stands for several
	homeRows   = 8     // companies listed in a group before "N more"
)

type homeGroup struct {
	ID, Title string
	Companies []actions.Company
	More      int // companies left off the list
	MoreHref  string
}

// eyeSegment is one part of the eye.
type eyeSegment struct{ Class, Dash, Turn string }

var eyeClass = map[string]string{groupYou: "eye-you", groupWaiting: "eye-waiting", groupNew: "eye-new", groupGone: "eye-gone"}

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
// the general overview has to do.
func (s *Server) homeData(p config.NamedProfile, now time.Time) (map[string]any, error) {
	if !inUS(p) {
		return nil, nil
	}
	o, err := s.act().Overview(p, now)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	total := 0
	for _, g := range o.Groups {
		counts[g.ID] = len(g.Companies)
		total += len(g.Companies)
	}
	if total == 0 {
		return nil, nil
	}
	moreYou := "/tasks"
	if o.ReplyWaits {
		moreYou = "/replies"
	}
	moreHref := map[string]string{groupYou: moreYou, groupWaiting: "/brokers?status=sent", groupNew: "/brokers?status=never", groupGone: "/pipeline?status=confirmed"}
	var groups []homeGroup
	for _, g := range o.Groups {
		if n := len(g.Companies); n > 0 {
			shown := min(n, homeRows)
			groups = append(groups, homeGroup{ID: g.ID, Title: g.Title, Companies: g.Companies[:shown], More: n - shown, MoreHref: moreHref[g.ID]})
		}
	}
	needYou, gone := counts[groupYou], counts[groupGone]
	left := total - gone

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
		lead = countWord(gone) + plural(gone, " has", " have") + " confirmed you’re gone, from " + fmt.Sprint(o.GoneSites) + plural(o.GoneSites, " website.", " websites.") + goesDark
	case counts[groupNew] == total:
		lead = "They collect, share or sell personal data. Ask them to delete yours." + goesDark
	}
	label := fmt.Sprintf("An eye that goes dark as companies let you go. %d of %d have.", gone, total)
	return map[string]any{
		"ProfileID": p.ID, "NoState": s.act().Cfg.NeedsState(p.Profile),
		"Title": "Home", "Headline": headline, "Lead": lead, "Left": left, "Eye": eye(counts), "EyeLabel": label,
		"Groups":  groups,
		"NeedYou": needYou, "OthersHref": moreYou, "Letters": o.Letters, "Unwritten": o.Unwritten, "Others": o.Elsewhere, "Forms": o.Forms, "Brokers": s.brokerTotal(),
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
