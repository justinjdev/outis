// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package template

import (
	"strings"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/history"
)

// Only the companies whose letters a person reads one by one get everything.
// The hundreds of others get what finds a record, and no more.
func TestOtherCompaniesGetNameEmailAndArea(t *testing.T) {
	p := config.Profile{
		FirstName: "Jane", LastName: "Sample", Email: "jane@example.com", Phone: "555-0100", Address: "1 Test Street",
		City: "Sampleville", State: "TX", ZipCode: "00000", DateOfBirth: "1990-01-02",
		AdditionalEmails: []string{"old@example.com"}, NameVariants: []string{"J. Sample"}, PreviousAddresses: []string{"2 Past Road"},
	}
	area := []string{"Jane Sample", "jane@example.com", "Sampleville", "TX", "00000", "old@example.com"}
	rest := []string{"555-0100", "1 Test Street", "1990-01-02", "J. Sample", "2 Past Road"}
	other, operator := broker.Broker{ID: "acme", Name: "Acme"}, broker.Broker{ID: broker.OperatorIDs[0], Name: "Operator"}
	render := func(cfg *config.Config, p config.Profile, b broker.Broker) string {
		t.Helper()
		e, err := NewEngine()
		if err != nil {
			t.Fatal(err)
		}
		if err := e.UseConfig(cfg); err != nil {
			t.Fatal(err)
		}
		m, err := e.Render("tdpsa", p, b)
		if err != nil {
			t.Fatal(err)
		}
		// the stored flag has to rebuild the same letter, whatever the settings are then
		fresh, _ := NewEngine()
		again, err := fresh.RenderAt("tdpsa", p, b, time.Now(), e.DetailsFor(p, b))
		if err != nil || again.Body != m.Body {
			t.Errorf("rebuilt letter to %s differs (%v)", b.Name, err)
		}
		return m.Body
	}
	check := func(name, body string, has, lacks []string) {
		t.Helper()
		for _, w := range has {
			if !strings.Contains(body, w) {
				t.Errorf("%s: lacks %q", name, w)
			}
		}
		for _, w := range lacks {
			if strings.Contains(body, w) {
				t.Errorf("%s: has %q", name, w)
			}
		}
	}
	all := append(append([]string{}, area...), rest...)
	check("other company", render(&config.Config{}, p, other), area, rest)
	check("people-search operator", render(&config.Config{}, p, operator), all, nil)
	check("full details chosen", render(&config.Config{Options: config.Options{FullDetails: true}}, p, other), all, nil)
	check("minimal wins", render(&config.Config{Options: config.Options{MinimalDetails: true}}, p, other), area[:2], append([]string{"Sampleville", "00000", "old@example.com"}, rest...))
	p.Country, p.State = "Germany", ""
	check("outside the US", render(&config.Config{}, p, other), []string{"1 Test Street", "555-0100"}, nil)

	if e, _ := NewEngine(); e.DetailsFor(p, other) != history.DetailsFull {
		t.Error("a profile outside the US is cut down")
	}
}
