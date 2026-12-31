// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package template

import (
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
)

func renderTDPSA(t *testing.T, b broker.Broker) Email {
	t.Helper()
	e, err := NewEngine()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Profile{FirstName: "Jane", LastName: "Sample", Email: "jane.sample@example.com", City: "Sampleville", State: "TX"}
	email, err := e.Render("tdpsa", p, b)
	if err != nil {
		t.Fatalf("render tdpsa: %v", err)
	}
	return *email
}

func TestRenderTDPSA(t *testing.T) {
	email := renderTDPSA(t, broker.Broker{Name: "Acme Data"})
	if !strings.Contains(email.Subject, "Texas") {
		t.Errorf("unexpected subject: %q", email.Subject)
	}
	for _, want := range []string{
		"Dear Acme Data privacy team,", "§ 541.051(b)(3)", "§ 541.051(b)(5)", "§ 541.052(f)", "45 days", "§ 541.053", "Remove every listing or profile of me from public display",
		"- Name: Jane Sample", "- City: Sampleville",
	} {
		if !strings.Contains(email.Body, want) {
			t.Errorf("body missing %q\n---\n%s", want, email.Body)
		}
	}
	for _, unwanted := range []string{"{{", "- Phone:", "- Date of birth:", "including, where", "California", "GDPR", "\n\n\n"} {
		if strings.Contains(email.Body, unwanted) {
			t.Errorf("body contains %q\n---\n%s", unwanted, email.Body)
		}
	}
}

func TestTDPSANamesTheOtherSitesABrokerMayCover(t *testing.T) {
	email := renderTDPSA(t, broker.Broker{Name: "Acme Data", AlsoCovers: []string{"one.example", "two.example"}})
	if want := "including, where that applies, one.example, two.example"; !strings.Contains(email.Body, want) {
		t.Errorf("body missing %q\n---\n%s", want, email.Body)
	}
}
