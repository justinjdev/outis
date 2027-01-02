// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/broker"
)

// The page to send a letter by hand never guesses the law: it asks where the
// person lives, and sends them to the form of a company that takes no email there.
func TestManualLetterAsksWhereYouLive(t *testing.T) {
	const ask, form, letter = "doesn’t say where you live", "takes no requests by email from where you live", `id="email-body"`
	for name, c := range map[string]struct {
		country, state, id string
		want               []string
		not                []string
	}{
		"nothing known":       {"", "", "acme", []string{ask, "/settings/profiles/default/edit"}, []string{letter, form}},
		"Germany":             {"DE", "", "acme", []string{letter, "Article 17"}, []string{ask, form}},
		"Texas":               {"US", "Texas", "acme", []string{letter, "Texas Data Privacy"}, []string{ask, form, "GDPR"}},
		"US without a state":  {"US", "", "acme", []string{letter, "Add your state"}, []string{ask, form, "GDPR"}},
		"no email in the US":  {"US", "Texas", "euonly", []string{form, "https://euonly.example/optout"}, []string{letter, ask, "eu@euonly.example", "mark-sent"}},
		"email where allowed": {"DE", "", "euonly", []string{letter, "eu@euonly.example"}, []string{ask, form}},
	} {
		cfg := testConfig()
		cfg.Profiles[0].Country, cfg.Profiles[0].State = c.country, c.state
		s := newTestServer(t, cfg)
		s.brokerDB.Store(&broker.BrokerDatabase{Brokers: []broker.Broker{
			{ID: "acme", Name: "Acme", Email: "privacy@acme.example", Region: "us", Category: "marketing"},
			{ID: "euonly", Name: "EU Only", Email: "eu@euonly.example", OptOutURL: "https://euonly.example/optout", EmailCountries: []string{"DE"}, Region: "us", Category: "people-search"},
		}})
		rec := do(t, s, http.MethodGet, "/brokers/"+c.id+"/email", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", name, rec.Code)
		}
		for _, w := range c.want {
			if !strings.Contains(rec.Body.String(), w) {
				t.Errorf("%s: lacks %q", name, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(rec.Body.String(), n) {
				t.Errorf("%s: has %q", name, n)
			}
		}
	}
}

func TestNothingIsSentWithoutACountry(t *testing.T) {
	cfg := testConfig()
	cfg.Profiles[0].Country = ""
	s := newTestServer(t, cfg)
	if msg := s.sendRefusal(s.getConfig(), "default"); !strings.Contains(msg, "where you live") {
		t.Errorf("refusal = %q", msg)
	}
}
