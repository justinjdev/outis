// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

func homePage(t *testing.T, s *Server) string {
	t.Helper()
	rec := do(t, s, http.MethodGet, "/", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// asked records a letter to id and where its request stands now.
func asked(t *testing.T, s *Server, id string, at time.Time, stage history.PipelineStatus) {
	t.Helper()
	if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Template: "tdpsa", Status: history.StatusSent, SentAt: at}); err != nil {
		t.Fatal(err)
	}
	if stage != "" {
		if err := s.historyStore.OverridePipelineStatus("default", id, stage); err != nil {
			t.Fatal(err)
		}
	}
}

// inGroup is the part of the page under the heading with this id.
func inGroup(t *testing.T, page, id string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<section class="who" id="` + id + `".*?</section>`).FindString(page)
	return m
}

// Filling in a company's form is not its answer, so "Done" must not say that it
// deleted anything. Neither is opening its confirmation link.
func TestDoneIsNotAConfirmation(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	recent := time.Now().AddDate(0, 0, -5)
	asked(t, s, "truth-now", recent, history.PipelineFormRequired)
	asked(t, s, "infopay", recent, history.PipelineAwaitingConfirmation)
	for _, r := range []history.BrokerResponse{
		{BrokerID: "truth-now", ResponseType: "form_required", FormURL: "https://truth-now.example/optout"},
		{BrokerID: "infopay", ResponseType: "confirmation_required", ConfirmURL: "https://infopay.example/c?t=1"},
	} {
		r.ProfileID, r.BrokerName, r.ReceivedAt = "default", r.BrokerID, time.Now()
		if err := s.historyStore.AddBrokerResponse(&r); err != nil {
			t.Fatal(err)
		}
	}
	if a, err := s.historyStore.GetActionItems("default"); err != nil || len(a.Forms) != 1 || len(a.Confirms) != 1 {
		t.Fatalf("before: %+v %v", a, err)
	}
	post(t, s, "/forms/truth-now/complete", nil)
	post(t, s, "/forms/infopay/link-opened", nil)

	requests, err := s.latestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]history.PipelineStatus{"truth-now": history.PipelineFormFilled, "infopay": history.PipelineLinkOpened} {
		if got := requests[id]; got.PipelineStatus != want || got.PipelineActor != "human" {
			t.Errorf("%s: %s by %q, want %s", id, got.PipelineStatus, got.PipelineActor, want)
		}
	}
	if a, err := s.historyStore.GetActionItems("default"); err != nil || a.Total() != 0 {
		t.Errorf("still to do: %+v %v", a, err)
	}
	page := homePage(t, s)
	for _, want := range []string{"You sent its form", "You confirmed your request, now it has to answer"} {
		if !strings.Contains(page, want) {
			t.Errorf("Home doesn't say %q", want)
		}
	}
}

func TestHomeSortsCompaniesByWhereTheyStand(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	now := time.Now()
	recent := now.AddDate(0, 0, -5)
	asked(t, s, "infopay", recent, "")
	asked(t, s, "intelius", now.AddDate(0, 0, -50), "")
	asked(t, s, "whitepages", recent, history.PipelineRejected)
	asked(t, s, "beenverified", recent, history.PipelineConfirmed)
	asked(t, s, "truthfinder", recent, history.PipelineNoData)
	asked(t, s, "truth-now", recent, history.PipelineFormRequired)
	if err := s.historyStore.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: "truth-now", BrokerName: "truth-now", ResponseType: "form_required", FormURL: "https://truth-now.example/optout", ReceivedAt: now}); err != nil {
		t.Fatal(err)
	}
	page := homePage(t, s)
	for group, want := range map[string][]string{
		"you":     {"whitepages Inc", "It said no", "truth-now Inc", "Sent you to a web form", "intelius Inc", "No answer by " + now.AddDate(0, 0, -5).Format("January 2")},
		"waiting": {"infopay Inc", "Must answer by " + recent.AddDate(0, 0, 45).Format("January 2")},
		"new":     {"family-tree-now-llc Inc", "Letter not sent yet"},
		"gone":    {"beenverified Inc", "Confirmed", "truthfinder Inc", "Says it has nothing on you"},
	} {
		got := inGroup(t, page, group)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("group %q lacks %q:\n%s", group, w, got)
			}
		}
	}
	if !strings.Contains(page, "Ten companies may still see you") {
		t.Error("the headline does not count the companies left")
	}
	if n := strings.Count(page, `class="eye-seg`); n != len(broker.OperatorIDs)+1 { // and Spokeo
		t.Errorf("the eye has %d segments, want %d", n, len(broker.OperatorIDs)+1)
	}
	if n := strings.Count(page, `class="eye-seg eye-gone"`); n != 2 {
		t.Errorf("%d segments are dark, want 2", n)
	}
	if !strings.Contains(page, "Finish 3 that need you") || !strings.Contains(page, "Review 6 letters") {
		t.Error("the two next steps are not offered")
	}
}

// Listed again after it said it had removed the listing: not gone.
func TestHomeBringsBackACompanyThatListsYouAgain(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for i := range s.brokers().Brokers {
		s.brokers().Brokers[i].Website = "https://site.example"
	}
	asked(t, s, "infopay", time.Now().AddDate(0, 0, -40), history.PipelineConfirmed)
	if err := s.historyStore.AddListingCheck("default", "infopay", history.CheckListed, ""); err != nil {
		t.Fatal(err)
	}
	page := homePage(t, s)
	if got := inGroup(t, page, "you"); !strings.Contains(got, "infopay Inc") || !strings.Contains(got, "Listed you again") {
		t.Errorf("infopay is not brought back: %s", got)
	}
}

func TestHomeWhenEveryCompanyIsDone(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for _, id := range append([]string{"spokeo"}, broker.OperatorIDs...) {
		asked(t, s, id, time.Now(), history.PipelineConfirmed)
	}
	page := homePage(t, s)
	if !strings.Contains(page, "You’re nobody to them now") || strings.Contains(page, "that need you") {
		t.Error("the finished state is missing")
	}
}

func TestMenu(t *testing.T) {
	link := regexp.MustCompile(`<a href="([^"]+)" class="nav-link( active)?"[^>]*>([^<]+)</a>`)
	menu := func(s *Server, path string) (labels []string, active string) {
		for _, m := range link.FindAllStringSubmatch(do(t, s, http.MethodGet, path, false).Body.String(), -1) {
			labels = append(labels, m[3])
			if m[2] != "" {
				active += m[3]
			}
		}
		return labels, active
	}
	s := lettersServer(t, smtptest.Start(t))
	for path, want := range map[string]string{"/": "Home", "/letters": "Letters", "/forms": "Forms", "/pipeline": "Replies", "/tasks": "Replies", "/settings": "Settings", "/brokers": "Settings", "/history": "Settings"} {
		labels, active := menu(s, path)
		if !slices.Equal(labels, []string{"Home", "Letters", "Forms", "Replies", "Settings"}) {
			t.Errorf("%s: menu = %v", path, labels)
		}
		if active != want {
			t.Errorf("%s: current item = %q, want %q", path, active, want)
		}
	}
	page := do(t, s, http.MethodGet, "/settings", false).Body.String()
	for _, href := range []string{"/brokers", "/history"} {
		if !strings.Contains(page, `<a href="`+href+`" class="subnav-link`) {
			t.Errorf("Settings does not lead to %s", href)
		}
	}
	// without the letters, the broker list is how you send
	setOptions(s, func(c *config.Config) {
		c.Profiles = slices.Clone(c.Profiles)
		c.Profiles[0].Country, c.Profiles[0].State = "Germany", ""
	})
	if labels, active := menu(s, "/brokers"); !slices.Equal(labels, []string{"Home", "Brokers", "Replies", "Settings"}) || active != "Brokers" {
		t.Errorf("German menu = %v, current %q", labels, active)
	}
}

func TestPagesCarryTheNewName(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for _, path := range []string{"/", "/letters", "/pipeline", "/settings", "/brokers", "/history", "/tasks", "/setup/"} {
		page := do(t, s, http.MethodGet, path, false).Body.String()
		if !strings.Contains(page, "- Outis</title>") {
			t.Errorf("%s: the title lacks the name", path)
		}
		if !strings.Contains(page, `Based on <a href="https://github.com/drumandbytes/delistd"`) {
			t.Errorf("%s: no credit to Delistd", path)
		}
		body := strings.ToLower(strings.ReplaceAll(page, `"https://github.com/drumandbytes/delistd" target="_blank" rel="noopener">Delistd</a>`, ""))
		if i := strings.Index(body, "delistd"); i >= 0 {
			t.Errorf("%s still says Delistd: %q", path, body[max(0, i-60):min(len(body), i+60)])
		}
	}
}
