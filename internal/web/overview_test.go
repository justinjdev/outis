// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"html"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

var whoRow = regexp.MustCompile(`(?s)<strong>([^<]*)</strong>.*?<span class="who-note">(?:<a href="([^"]*)">)?([^<]*)`)

// Every way a company can stand, with what the page said before the sorting
// moved to internal/actions.
func TestHomeSaysWhatItAlwaysSaid(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	s.brokers().Brokers = append(s.brokers().Brokers,
		broker.Broker{ID: "form-sent", Name: "Form Sent", OptOutURL: "https://form-sent.example/out", Region: "us", Category: "people-search"},
		broker.Broker{ID: "form-open", Name: "Form Open", OptOutURL: "https://form-open.example/out", Region: "us", Category: "people-search"})
	now := time.Now()
	recent, old := now.AddDate(0, 0, -5), now.AddDate(0, 0, -50)
	day := func(at time.Time) string { return at.Format("January 2") }
	add := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	reply := func(id, kind, form string) {
		t.Helper()
		add(s.historyStore.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: id, BrokerName: id, ResponseType: kind, FormURL: form, ReceivedAt: now}))
	}
	review := func(n int64, id, state, letter, summary string) {
		t.Helper()
		add(s.historyStore.SaveAIReview(&history.AIReview{ResponseID: n, ProfileID: "default", BrokerID: id, BrokerName: id, State: state, Letter: letter, Summary: summary}))
	}

	asked(t, s, "infopay", recent, "")
	asked(t, s, "intelius", old, "")
	asked(t, s, "beenverified", old, "") // overdue, but Claude reminded it
	review(901, "beenverified", history.AISent, "overdue", "")
	asked(t, s, "whitepages", recent, history.PipelineRejected)
	asked(t, s, "truthfinder", recent, history.PipelineRejected) // left at that
	review(902, "truthfinder", history.AILeft, "", "")
	asked(t, s, "instantcheckmate", recent, history.PipelineRejected)
	review(903, "instantcheckmate", history.AIWaiting, "", "It wants a former address")
	asked(t, s, "truth-now", recent, history.PipelineFormRequired)
	reply("truth-now", "form_required", "https://truth-now.example/optout")
	asked(t, s, "spokeo", recent, history.PipelineFormRequired) // gave no link
	asked(t, s, "peoplefinders-llc", recent, history.PipelineConfirmed)
	reply("peoplefinders-llc", "success", "")
	asked(t, s, "truepeoplesearch", recent, history.PipelineNoData)
	add(s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: "form-sent", BrokerName: "Form Sent", Template: history.MethodForm, SentMethod: history.MethodForm, Status: history.StatusSent, SentAt: recent}))
	asked(t, s, "left-the-list", recent, history.PipelineFormRequired) // elsewhere
	reply("left-the-list", "form_required", "https://left.example/optout")
	review(904, "another-left", history.AIWaiting, "", "It wants a phone number") // and so is this

	page := homePage(t, s)
	for group, want := range map[string][]string{
		"you": {
			"instantcheckmate Inc | /replies#r903 | It wants a former address",
			"intelius Inc | /letters | No answer by " + day(old.AddDate(0, 0, 45)),
			"Spokeo | /pipeline?status=form_required | Sent you to a web form",
			"truth-now Inc | /tasks | Sent you to a web form",
			"whitepages Inc | /pipeline?status=rejected | It said no",
		},
		"waiting": {
			"Form Sent |  | You sent its form " + day(recent),
			"beenverified Inc |  | Reminded it of the deadline " + day(now),
			"infopay Inc |  | Must answer by " + day(recent.AddDate(0, 0, 45)),
			"truthfinder Inc |  | It said no, and you left it",
		},
		"new": {
			"family-tree-now-llc Inc | /letters | Letter not sent yet",
			"mississippi-tornado-alley-llc Inc | /letters | Letter not sent yet",
		},
		"gone": {
			"peoplefinders-llc Inc |  | Confirmed " + day(now),
			"truepeoplesearch Inc |  | Says it has nothing on you",
		},
	} {
		var got []string
		for _, m := range whoRow.FindAllStringSubmatch(inGroup(t, page, group), -1) {
			got = append(got, html.UnescapeString(m[1]+" | "+m[2]+" | "+m[3]))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", group, got, want)
		}
	}
	for _, want := range []string{"Eleven companies may still see you", "Finish 5 that need you", "Review 4 letters", `<a href="/replies">2 more from the broker list need you</a>`, "1 more only takes a web form"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

var ledgerLink = regexp.MustCompile(`<li><a href="([^"]*)"><span>([^<]*)</span><span class="num([^"]*)">(\d+)</span>`)

// The home page outside the United States, as it counted before get_overview
// shared its rows.
func TestHomeElsewhereCountsWhatItAlwaysCounted(t *testing.T) {
	s := smokeServer(t)
	now := time.Now()
	for id, stage := range map[string]history.PipelineStatus{
		"a": "", "b": history.PipelineAwaitingResponse, "c": history.PipelineAwaitingResponse, "d": history.PipelineConfirmed,
		"e": history.PipelineRejected, "f": history.PipelineNoData, "g": history.PipelineFormRequired,
	} {
		asked(t, s, id, now, stage)
	}
	for _, r := range []history.BrokerResponse{{BrokerID: "g", ResponseType: "form_required", FormURL: "https://g.example/out"}, {BrokerID: "b", ResponseType: "unknown", NeedsReview: true}} {
		r.ProfileID, r.BrokerName, r.ReceivedAt = "default", r.BrokerID, now
		if err := s.historyStore.AddBrokerResponse(&r); err != nil {
			t.Fatal(err)
		}
	}
	rec := do(t, s, http.MethodGet, "/", false)
	var got []string
	for _, m := range ledgerLink.FindAllStringSubmatch(rec.Body.String(), -1) {
		got = append(got, html.UnescapeString(strings.Join(m[1:], "|")))
	}
	want := []string{
		"/pipeline?status=awaiting_response|Waiting for Reply||2", "/pipeline?status=confirmed|Removal Confirmed| text-success|1",
		"/pipeline?status=rejected|Request Rejected| text-error|1", "/pipeline?status=no_data_held|No data held||1", "/pipeline?view=actions|Action Needed| text-warning|2",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
