// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package template

import (
	"slices"
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
)

func renderState(t *testing.T, id string) Email {
	t.Helper()
	e, err := NewEngine()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Profile{FirstName: "Jane", LastName: "Sample", Email: "jane.sample@example.com", City: "Sampleville"}
	email, err := e.Render(id, p, broker.Broker{Name: "Acme Data", AlsoCovers: []string{"one.example"}})
	if err != nil {
		t.Fatalf("render %s: %v", id, err)
	}
	return *email
}

// Every state's letter must name that state and nobody else's law.
func TestEveryStateLetterRenders(t *testing.T) {
	for _, l := range config.StateLaws {
		email := renderState(t, l.ID)
		if !strings.Contains(email.Body, l.State) || !strings.Contains(email.Body, "Jane Sample") {
			t.Errorf("%s: body does not name %s and the person\n%s", l.ID, l.State, email.Body)
		}
		if email.Subject == "" || !strings.HasPrefix(email.Body, "Dear Acme Data privacy team,\n") {
			t.Errorf("%s: subject %q, body starts %.40q", l.ID, email.Subject, email.Body)
		}
		for _, bad := range []string{"{{", "<no value>", "%!", "()", "\n\n\n", "..", "  "} {
			if strings.Contains(email.Body, bad) {
				t.Errorf("%s: body contains %q\n%s", l.ID, bad, email.Body)
			}
		}
		for _, other := range config.StateLaws {
			if other.State != l.State && !strings.Contains(l.State, other.State) && strings.Contains(email.Body, other.State) {
				t.Errorf("%s: names %s", l.ID, other.State)
			}
		}
	}
}

func TestStateLettersCiteTheirOwnSections(t *testing.T) {
	cases := []struct {
		id         string
		want, lack []string
	}{
		{"us-va", []string{"whether it came from me or from other sources (§ 59.1-577(A)(3))", "§ 59.1-577(A)(5)", "within 45 days", "appeal under § 59.1-577(C)"}, []string{"list of third parties"}},
		{"us-ut", []string{"For what I gave you, that is my right under § 13-61-201(2)", "I ask you to delete what you got elsewhere too"}, []string{"appeal", "profiling"}},
		{"us-ia", []string{"within 90 days", "that is my right under § 715D.3(1)(b)"}, []string{"profiling"}},
		{"us-or", []string{"data you derived about me", "list of third parties that ORS 646A.574(1)(a)(B)"}, nil},
		{"us-ct", []string{"inferences drawn from it", "§ 42-518(a)(7)"}, nil},
		{"us-tn", []string{"Delete all personal information"}, []string{"personal data"}},
		{"us-nv", []string{"NRS 603A.346", "within 60 days", "give no right to deletion"}, []string{"appeal"}},
		{"ccpa", []string{"Section 1798.130(a)(2)(A)", "section 1798.120(a)", "from me or about me"}, []string{"1798.105(c) and"}},
	}
	for _, c := range cases {
		body := renderState(t, c.id).Body
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q\n%s", c.id, w, body)
			}
		}
		for _, l := range c.lack {
			if strings.Contains(body, l) {
				t.Errorf("%s: contains %q\n%s", c.id, l, body)
			}
		}
	}
}

func TestSharedStateTemplateIsNotPickable(t *testing.T) {
	e, err := NewEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Render(stateLetter, config.Profile{}, broker.Broker{}); err == nil || slices.Contains(config.BuiltinTemplates, stateLetter) {
		t.Error("us-state renders without a state")
	}
}
