// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

func TestExpectedPlaces(t *testing.T) {
	for _, c := range []struct{ site, form, want string }{
		{"https://www.acme.example/", "https://www.acme.example/optout", `[{"origin":"https://acme.example"},{"origin":"https://www.acme.example"}]`},
		{"https://acme.example", "https://privacy.acme.example/f", `[{"origin":"https://acme.example"},{"origin":"https://www.acme.example"},{"origin":"https://privacy.acme.example"},{"origin":"https://www.privacy.acme.example"}]`},
		{"http://acme.example", "https://acme.example:8443/f", `[{"origin":"https://acme.example"},{"origin":"https://www.acme.example"},{"origin":"https://acme.example:8443"},{"origin":"https://www.acme.example:8443"}]`},
		{"https://acme.example", "https://docs.google.com/forms/d/e/ID1/viewform", `[{"origin":"https://docs.google.com","path":"/forms/d/e/ID1/viewform"}]`},
		{"https://acme.example", "https://portal.example/dsar/form?formid=1&orgid=2", `[{"origin":"https://portal.example","path":"/dsar/form","query":{"formid":"1","orgid":"2"}}]`},
		{"https://acme.example", "https://portal.example/#/form/A1", `[{"origin":"https://portal.example","path":"/","route":"/form/A1"}]`},
		{"https://acme.example", "https://portal.example/f/#remove", `[{"origin":"https://portal.example","path":"/f"}]`},
		{"https://acme.example", "https://notacme.example/f", `[{"origin":"https://notacme.example","path":"/f"}]`},
		{"", "https://acme.example/form", `[{"origin":"https://acme.example","path":"/form"}]`},
		{"http://127.0.0.1:9", "http://127.0.0.1:9/form", `[{"origin":"http://127.0.0.1:9"}]`},
		{"https://acme.example", "http://acme.example/form", `null`},
		// A company that names its page on a shared portal as its website.
		{"https://portal.example/acme/", "https://portal.example/acme", `[{"origin":"https://portal.example","path":"/acme"}]`},
		{"https://acme.example/", "https://acme.example/", `[{"origin":"https://acme.example"},{"origin":"https://www.acme.example"}]`},
	} {
		got, _ := json.Marshal(expectedPlaces(broker.Broker{Website: c.site, OptOutURL: c.form}))
		if string(got) != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.form, got, c.want)
		}
	}
}

// accepts is the plugin's matching rule (extension/places.js).
func (p formPlace) accepts(u *url.URL) bool {
	if p.Origin != u.Scheme+"://"+strings.ToLower(u.Host) {
		return false
	}
	below := func(got, want string) bool {
		got, want = strings.TrimSuffix(got, "/"), strings.TrimSuffix(want, "/")
		return got == want || strings.HasPrefix(got, want+"/")
	}
	if !below(u.Path, p.Path) || p.Route != "" && !below(u.Fragment, p.Route) {
		return false
	}
	for k, v := range p.Query {
		if u.Query().Get(k) != v {
			return false
		}
	}
	return true
}

func TestNoListedFormExpectsAnothersPage(t *testing.T) {
	db, err := broker.BuiltIn()
	if err != nil {
		t.Fatal(err)
	}
	page := func(raw string) string { raw, _, _ = strings.Cut(raw, "#"); return strings.TrimSuffix(raw, "/") }
	elsewhere := 0
	for _, a := range db.Brokers {
		places := expectedPlaces(a)
		if len(places) != 1 || places[0].Path == "" {
			continue
		}
		elsewhere++
		for _, b := range db.Brokers {
			u, err := url.Parse(b.OptOutURL)
			if err != nil || b.OptOutURL == "" || a.Domain() == b.Domain() || page(a.OptOutURL) == page(b.OptOutURL) {
				continue // some companies share one page
			}
			if places[0].accepts(u) {
				t.Errorf("the form of %s would also be filled in at %s (%s)", a.ID, b.OptOutURL, b.ID)
			}
		}
	}
	if elsewhere < 100 {
		t.Errorf("only %d forms off the company's own domain: the test looks at too little", elsewhere)
	}
}

// pluginServer is formsServer for two people with full details.
func pluginServer(t *testing.T) *Server {
	t.Helper()
	s := formsServer(t)
	setOptions(s, func(c *config.Config) {
		sam := c.Profiles[0]
		sam.ID, sam.FirstName = "sam", "Sam"
		c.Profiles = append(c.Profiles[:1:1], sam)
		c.Profiles[0].AdvertisingIDs = []config.AdvertisingID{{Label: "Phone", ID: "11111111-2222-4333-8444-555555555555"}}
	})
	s.brokers().Brokers = append(s.brokers().Brokers,
		broker.Broker{ID: "plain", Name: "Plain Http", OptOutURL: "http://plain.example/form", Region: "us", Category: "marketing"},
		broker.Broker{ID: "both", Name: "Both", OptOutURL: "https://both.example/form", Region: "us", Category: "marketing", TakesAdID: true},
		broker.Broker{ID: "phones", Name: "Phones Only", OptOutURL: "https://phones.example/form", Region: "us", Category: broker.DeviceIDCategory, TakesAdID: true},
	)
	return s
}

func lacks(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("lacks %s", w)
		}
	}
}

func TestSheetCarriesTheHandover(t *testing.T) {
	p := html.UnescapeString(page(t, pluginServer(t), "/forms/spokeo"))
	lacks(t, p, `<meta name="outis" content="1">`, `id="outis-form"`, `data-format="1"`, `data-broker="spokeo"`, `data-company="Spokeo"`,
		`data-profile="default"`, `data-person="Jane Sample"`, `data-url="https://www.spokeo.com/optout"`,
		`data-expected="[{"origin":"https://www.spokeo.com","path":"/optout"}]"`, `data-sent="false"`, `id="outis-fill"`, `hidden>Open with the plugin</button>`,
		`data-value="Jane" data-field="first_name"`, `data-field="country" data-code="US"`, `id="outis-sent"`, `name="profile" value="default"`)
}

func TestFormsPageExplainsThePlugin(t *testing.T) {
	s := pluginServer(t)
	p := page(t, s, "/forms")
	note, list := strings.Index(p, `id="plugin-note"`), strings.Index(p, `id="first"`)
	if note < 0 || note > list {
		t.Fatalf("the note is at %d, the list at %d", note, list)
	}
	text, _, _ := strings.Cut(p[note:], "</div>")
	lacks(t, text, "Firefox plugin", "you still check and send each one yourself", "If you have it", "toolbar", "press Connect", "press Open with the plugin")
	if strings.Contains(text, "<a ") {
		t.Error("links to a plugin nobody can install yet")
	}

	s.brokers().Brokers = []broker.Broker{{ID: "mailed", Name: "Takes Email", Email: "p@mailed.example", Region: "us", Category: "marketing"}}
	if strings.Contains(page(t, s, "/forms"), "plugin-note") {
		t.Error("explains the plugin with no form to fill in")
	}
}

func TestSheetKeepsAdvertisingIDsFromThePlugin(t *testing.T) {
	s := pluginServer(t)
	both := page(t, s, "/forms/both")
	lacks(t, both, `data-value="11111111-2222-4333-8444-555555555555"`, `id="outis-fill"`)
	if strings.Contains(both, `data-value="11111111-2222-4333-8444-555555555555" data-field`) {
		t.Error("the plugin would get the advertising ID")
	}
	if phones := page(t, s, "/forms/phones"); strings.Contains(phones, "outis-form") || strings.Contains(phones, "outis-fill") {
		t.Error("offers to fill in the form of a company that only knows phones")
	}
}

func TestUnencryptedFormHasNoFillButton(t *testing.T) {
	p := page(t, pluginServer(t), "/forms/plain")
	lacks(t, p, `href="http://plain.example/form"`)
	if strings.Contains(p, "outis-fill") || strings.Contains(p, "outis-form") {
		t.Error("offers to fill in a page that is not encrypted")
	}
}

func TestSheetIsForTheNamedPerson(t *testing.T) {
	s := pluginServer(t)
	rec := do(t, s, http.MethodGet, "/forms/spokeo?profile=sam", false)
	lacks(t, rec.Body.String(), `data-value="Sam"`, `data-profile="sam"`, `name="profile" value="sam"`, "For Sam Sample")
	if c := rec.Header().Get("Set-Cookie"); strings.Contains(c, "profile") {
		t.Errorf("opening a sheet chose the person for every page: %s", c)
	}
	if rec := do(t, s, http.MethodGet, "/forms/spokeo?profile=nobody", false); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown person: %d", rec.Code)
	}
}

func TestSentFormIsRecordedForTheSheetsPerson(t *testing.T) {
	s := pluginServer(t)
	if rec := do(t, s, http.MethodPost, "/forms/spokeo/sent", false, url.Values{"profile": {"nobody"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown person: %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/forms/spokeo/sent", false, url.Values{"profile": {"sam"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("sent: %d %s", rec.Code, rec.Body)
	}
	for id, want := range map[string]int{"sam": 1, "default": 0} {
		if recs, err := s.historyStore.GetAllRequests(id); err != nil || len(recs) != want {
			t.Errorf("%s has %d records, want %d (%v)", id, len(recs), want, err)
		}
	}
	lacks(t, page(t, s, "/forms/spokeo?profile=sam"), `data-sent="true"`)
}

// standAt gives the company's latest request the stage and the template.
func standAt(t *testing.T, s *Server, id, template string, stage history.PipelineStatus) {
	t.Helper()
	err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Template: template, Status: history.StatusSent, SentAt: time.Date(2026, 3, 2, 12, 0, 0, 0, time.Local)})
	if err == nil {
		err = s.historyStore.UpdatePipelineStatus("default", id, stage)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A company can be settled without its form, and then a date or "sent" is wrong.
func TestSettledFormSaysWhatHappened(t *testing.T) {
	for name, c := range map[string]struct {
		template string
		stage    history.PipelineStatus
		says     string
		sent     bool
	}{
		"its form":             {history.MethodForm, history.PipelineFormFilled, "You sent its form on Mar 2, 2026", true},
		"form after a letter":  {"ccpa", history.PipelineFormFilled, "You sent its form", true},
		"link after a letter":  {"ccpa", history.PipelineLinkOpened, "You confirmed your request, now it has to answer", false},
		"link after its form":  {history.MethodForm, history.PipelineLinkOpened, "You confirmed your request, now it has to answer", false},
		"deleted, by a letter": {"ccpa", history.PipelineConfirmed, "It confirmed", false},
		"deleted, by its form": {history.MethodForm, history.PipelineConfirmed, "It confirmed", false},
		"holds nothing":        {"ccpa", history.PipelineNoData, "It says it has nothing on you", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := pluginServer(t)
			standAt(t, s, "spokeo", c.template, c.stage)
			sheet := page(t, s, "/forms/spokeo")
			lacks(t, sheet, ">"+c.says+".<", `data-standing="`+c.says+`"`, fmt.Sprintf(`data-sent="%v"`, c.sent))
			list := sectionOf(page(t, s, "/forms"), "sent")
			lacks(t, list, ">"+c.says+"<")
			if strings.Contains(sheet+list, "Mar 2") != strings.Contains(c.says, "Mar 2") {
				t.Error("gives the day of the letter for the form")
			}

			// "I sent it" from a sheet opened earlier adds nothing, and says so.
			rec := do(t, s, http.MethodPost, "/forms/spokeo/sent", false, url.Values{"profile": {"default"}})
			if to := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || to != "/forms/spokeo?already=1&profile=default" {
				t.Errorf("nothing to record: %d to %q", rec.Code, to)
			}
			if recs, err := s.historyStore.GetAllRequests("default"); err != nil || len(recs) != 1 {
				t.Errorf("%d records, want the one there was (%v)", len(recs), err)
			}
		})
	}
}

func TestNewlySentFormIsRecordedOnce(t *testing.T) {
	s := pluginServer(t)
	standAt(t, s, "spokeo", "ccpa", history.PipelineFormRequired)
	lacks(t, page(t, s, "/forms/spokeo"), `data-sent="false"`, `data-standing=""`, `id="outis-sent"`)
	for _, want := range []string{"/forms", "/forms/spokeo?already=1&profile=default"} {
		if to := do(t, s, http.MethodPost, "/forms/spokeo/sent", false, url.Values{"profile": {"default"}}).Header().Get("Location"); to != want {
			t.Errorf("sent to %q, want %q", to, want)
		}
	}
	lacks(t, page(t, s, "/forms/spokeo"), "You sent its form on "+time.Now().Format("Jan 2, 2006"), `data-sent="true"`)
}
