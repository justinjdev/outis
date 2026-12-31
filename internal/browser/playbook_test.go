// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/playbook"
)

// Every refusal here comes before Chrome starts, so nothing was opened.
func TestPlaybookRefusedBeforeOpening(t *testing.T) {
	run := func(p playbook.Playbook, profile *config.Profile, agent string) error {
		b, err := New(BrowserConfig{ExecutablePath: "/nonexistent/chrome", UserAgent: agent}, profile, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		_, err = b.RunPlaybook(p, "whitepages", true)
		return err
	}
	const site = "https://form.example"
	without := func(change func(*config.Profile)) *config.Profile {
		p := texan()
		change(p)
		return p
	}
	edited := func(change func([]playbook.Action) []playbook.Action) playbook.Playbook {
		p := whitepages(t, site)
		for i := range p.Steps {
			if p.Steps[i].Type == "optOut" {
				p.Steps[i].Actions = change(p.Steps[i].Actions)
			}
		}
		return p
	}
	add := func(a playbook.Action) playbook.Playbook {
		return edited(func(all []playbook.Action) []playbook.Action { return append([]playbook.Action{a}, all...) })
	}

	for name, tc := range map[string]struct {
		p       playbook.Playbook
		profile *config.Profile
		agent   string
		want    string
	}{
		"no email":          {whitepages(t, site), without(func(p *config.Profile) { p.Email = "" }), "", "email"},
		"no city":           {whitepages(t, site), without(func(p *config.Profile) { p.City = " " }), "", "city"},
		"state spelled out": {whitepages(t, site), without(func(p *config.Profile) { p.State = "Texas" }), "", "two-letter"},
		"captcha step":      {add(playbook.Action{Type: "solveCaptcha"}), texan(), "", "CAPTCHA"},
		"needs a listing":   {add(playbook.Action{Type: "fillForm", Elements: []playbook.Element{{Type: "profileUrl"}}}), texan(), "", "listing"},
		"nested actions":    {add(playbook.Action{Type: "condition"}), texan(), "", "condition"},
		"unknown field":     {add(playbook.Action{Type: "fillForm", Elements: []playbook.Element{{Type: "ssn"}}}), texan(), "", "ssn"},
		"unknown detail":    {add(playbook.Action{Type: "executeScript", Script: "x(userProfile.age)"}), texan(), "", "age"},
		"second click":      {add(playbook.Action{Type: "click", Elements: []playbook.Element{{Selector: "a"}}}), texan(), "", "click"},
		"no confirmation": {edited(func(a []playbook.Action) []playbook.Action { return a[:len(a)-1] }), texan(), "",
			"confirmation"},
		"set user agent": {whitepages(t, site), texan(), "Mozilla/5.0 (Windows)", "user agent"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := run(tc.p, tc.profile, tc.agent); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one mentioning %q", err, tc.want)
			}
		})
	}
}
