// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package playbook

import (
	"slices"
	"strings"
	"testing"
)

func parse(t *testing.T, actions string) Playbook {
	t.Helper()
	p, err := Parse([]byte(`{"name":"Acme","url":"acme.example","optOutUrl":"https://acme.example/optout","steps":[
		{"stepType":"scan","actions":[{"actionType":"navigate","url":"https://acme.example/s"}]},
		{"stepType":"optOut","optOutType":"formOptOut","actions":[` + actions + `]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlainFormHasNoBlockers(t *testing.T) {
	p := parse(t, `{"actionType":"navigate","url":"https://acme.example/optout"},
		{"actionType":"fillForm","selector":"form","elements":[{"type":"email","selector":"#e"}]},
		{"actionType":"click","elements":[{"type":"button","selector":"#go"}]},
		{"actionType":"expectation","expectations":[{"type":"text","selector":"body","expect":"Received"}]}`)
	if got := p.Blockers(); len(got) != 0 {
		t.Errorf("Blockers() = %v, want none", got)
	}
	if p.NeedsListing() {
		t.Error("NeedsListing() = true for a form that asks only for an email")
	}
}

func TestCaptchaStepIsABlockerAtAnyDepth(t *testing.T) {
	const solve = `{"actionType":"solveCaptcha","selector":"#c"}`
	for name, actions := range map[string]string{ //nolint:gosec // made-up form steps, no credentials
		"top level":            solve,
		"inside a condition":   `{"actionType":"condition","expectations":[],"actions":[` + solve + `]}`,
		"inside two levels":    `{"actionType":"condition","actions":[{"actionType":"expectation","actions":[` + solve + `]}]}`,
		"waiting for a token":  `{"actionType":"expectation","expectations":[{"type":"element","selector":"//input[@name='cf-turnstile-response' and @value != '']"}]}`,
		"script arms a widget": `{"actionType":"executeScript","script":"turnstile.render('#c')"}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := parse(t, actions).Blockers()
			if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "CAPTCHA") }) {
				t.Errorf("Blockers() = %v, want a CAPTCHA blocker", got)
			}
		})
	}
}

func TestUnknownActionIsABlocker(t *testing.T) {
	got := parse(t, `{"actionType":"teleport"}`).Blockers()
	if len(got) != 1 || !strings.Contains(got[0], "teleport") {
		t.Errorf("Blockers() = %v, want the unknown action named", got)
	}
}

func TestCaptchaInTheScanStepDoesNotBlockTheOptOut(t *testing.T) {
	p, err := Parse([]byte(`{"name":"A","url":"a.example","optOutUrl":"https://a.example/o","steps":[
		{"stepType":"scan","actions":[{"actionType":"solveCaptcha"}]},
		{"stepType":"optOut","optOutType":"formOptOut","actions":[{"actionType":"navigate","url":"https://a.example/o"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Blockers(); len(got) != 0 {
		t.Errorf("Blockers() = %v, want none", got)
	}
}

func TestNeedsListing(t *testing.T) {
	for name, actions := range map[string]string{
		"asks for the listing's URL": `{"actionType":"fillForm","elements":[{"type":"profileUrl","selector":"#u"}]}`,
		"clicks the matched row":     `{"actionType":"click","elements":[{"type":"button","selector":"a","parent":{"profileMatch":{"selector":"tr"}}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if !parse(t, actions).NeedsListing() {
				t.Error("NeedsListing() = false")
			}
		})
	}
}

func TestParseRejectsUnusablePlaybooks(t *testing.T) {
	for name, doc := range map[string]string{
		"not JSON":        `{`,
		"no opt-out step": `{"name":"A","url":"a.example","steps":[{"stepType":"scan"}]}`,
		"no url":          `{"name":"A","steps":[{"stepType":"optOut","optOutType":"formOptOut"}]}`,
		"plain http":      `{"name":"A","url":"a.example","steps":[{"stepType":"optOut","optOutType":"formOptOut","actions":[{"actionType":"navigate","url":"http://a.example/o"}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(doc)); err == nil {
				t.Error("Parse accepted it")
			}
		})
	}
}

func TestShippedPlaybooksAreRunnable(t *testing.T) {
	all, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 {
		t.Errorf("got %d playbooks, want 6", len(all))
	}
	var direct []string
	for _, p := range all {
		if got := p.Blockers(); len(got) != 0 {
			t.Errorf("%s: %v", p.URL, got)
		}
		if !p.NeedsListing() {
			direct = append(direct, p.URL)
		}
	}
	if !slices.Equal(direct, []string{"411.com"}) {
		t.Errorf("playbooks that need no listing = %v, want only 411.com", direct)
	}
}
