// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"testing"
	"time"
)

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestStateLawsAreComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, l := range StateLaws {
		for _, key := range []string{l.ID, l.Code, l.State} {
			if key == "" || seen[key] {
				t.Errorf("%s: %q is empty or used twice", l.ID, key)
			}
			seen[key] = true
		}
		if l.Name == "" || l.Cite == "" || l.Respond == "" || l.Days == 0 || l.Extend == 0 {
			t.Errorf("%s: incomplete row: %+v", l.ID, l)
		}
		if l.Since != "" && day(l.Since).Year() < 2027 {
			t.Errorf("%s: Since is only for a law that had not started when the row was written", l.ID)
		}
		if !slices.Contains(BuiltinTemplates, l.ID) {
			t.Errorf("%s cannot be picked as a template", l.ID)
		}
	}
}

func TestStateTemplate(t *testing.T) {
	cases := []struct{ country, state, on, want string }{
		{"US", "VA", "2026-12-31", "us-va"},
		{"United States", " virginia ", "2026-12-31", "us-va"},
		{"", "CA", "2026-12-31", "ccpa"},
		{"US", "Ohio", "2026-12-31", ""},
		{"US", "FL", "2026-12-31", ""},
		{"Germany", "DE", "2026-12-31", ""},
		{"US", "OK", "2026-12-31", ""},
		{"US", "OK", "2027-01-01", "us-ok"},
		{"US", "LA", "2026-12-31", ""},
		{"US", "LA", "2027-01-01", "us-la"},
		{"US", "AL", "2027-04-30", ""},
		{"US", "AL", "2027-05-01", "us-al"},
	}
	for _, c := range cases {
		if got := (Profile{Country: c.country, State: c.state}).StateTemplate(day(c.on)); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}

func TestRequestTemplateInTheUS(t *testing.T) {
	old := StateLaws
	t.Cleanup(func() { StateLaws = old })
	StateLaws = append(slices.Clone(old), StateLaw{ID: "us-zz", Code: "ZZ", State: "Futureland", Since: "9999-01-01"})
	cases := []struct {
		tmpl, country, state string
		off                  bool
		want, wrong          string
	}{
		{"gdpr", "US", "TX", false, "tdpsa", ""},
		{"", "US", "Virginia", false, "us-va", ""},
		{"gdpr", "", "Nevada", false, "us-nv", ""},
		{"gdpr", "US", "Ohio", false, "generic", ""},
		{"gdpr", "US", "ZZ", false, "generic", ""},
		{"us-zz", "US", "ZZ", false, "generic", ""},
		{"gdpr", "Germany", "TX", false, "gdpr", ""},
		{"gdpr", "US", "TX", true, "gdpr", "tdpsa"},
		{"tdpsa", "US", "VA", false, "tdpsa", "us-va"},
		{"custom", "US", "VA", false, "custom", ""},
		{"ccpa", "US", "Ohio", false, "ccpa", ""},
	}
	for _, c := range cases {
		cfg, p := &Config{Options: Options{Template: c.tmpl, NoLocalLaw: c.off}}, Profile{Country: c.country, State: c.state}
		if got := cfg.RequestTemplate(p); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
		if l, wrong := cfg.WrongStateLaw(p); l.ID != c.wrong || wrong != (c.wrong != "") {
			t.Errorf("%+v: wrong law = %q, %v", c, l.ID, wrong)
		}
	}
}
