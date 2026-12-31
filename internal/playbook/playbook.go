// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package playbook reads the step-by-step opt-out descriptions DuckDuckGo
// publishes for people-search sites and says which of them can run here
// without a person. The files in playbooks/ are DuckDuckGo's, unmodified,
// under the Apache License 2.0 (playbooks/LICENSE).
package playbook

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
)

//go:embed playbooks/*.json
var builtin embed.FS

// Playbook is one site's description.
type Playbook struct {
	Name      string `json:"name"`
	URL       string `json:"url"` // bare host
	Version   string `json:"version"`
	OptOutURL string `json:"optOutUrl"`
	Steps     []Step `json:"steps"`
}

// Step is a scan or an opt-out.
type Step struct {
	Type       string   `json:"stepType"`
	OptOutType string   `json:"optOutType"`
	Actions    []Action `json:"actions"`
}

// Action is one thing to do on the page.
type Action struct {
	Type         string        `json:"actionType"`
	URL          string        `json:"url"`
	Selector     string        `json:"selector"`
	DataSource   string        `json:"dataSource"`
	Script       string        `json:"script"`
	Elements     []Element     `json:"elements"`
	Expectations []Expectation `json:"expectations"`
	Actions      []Action      `json:"actions"` // run when the expectations hold
}

// Element is a field to fill or a control to click.
type Element struct {
	Type     string `json:"type"`
	Selector string `json:"selector"`
	// Parent narrows the element to the row that matches the person.
	Parent json.RawMessage `json:"parent"`
}

// Expectation is a condition the page must meet.
type Expectation struct {
	Type         string `json:"type"` // element, text or url
	Selector     string `json:"selector"`
	Expect       string `json:"expect"`
	FailSilently bool   `json:"failSilently"`
}

var (
	supported   = []string{"navigate", "expectation", "condition", "fillForm", "click", "executeScript", "generateEmail", "emailConfirmation"}
	captchaMark = regexp.MustCompile(`(?i)turnstile|captcha`)
)

// Parse reads one playbook and refuses one without a form opt-out or with a
// page that is not https.
func Parse(data []byte) (Playbook, error) {
	var p Playbook
	if err := json.Unmarshal(data, &p); err != nil {
		return Playbook{}, fmt.Errorf("reading playbook: %w", err)
	}
	if p.URL == "" {
		return Playbook{}, errors.New("playbook has no url")
	}
	if !slices.ContainsFunc(p.Steps, isFormOptOut) {
		return Playbook{}, fmt.Errorf("%s: no form opt-out step", p.URL)
	}
	for a := range p.optOut() {
		if a.Type != "navigate" {
			continue
		}
		if u, err := url.Parse(a.URL); err != nil || u.Scheme != "https" {
			return Playbook{}, fmt.Errorf("%s: opt-out page is not https", p.URL)
		}
	}
	return p, nil
}

// Builtin returns the shipped playbooks, ordered by file name.
func Builtin() ([]Playbook, error) {
	files, err := builtin.ReadDir("playbooks")
	if err != nil {
		return nil, err
	}
	var all []Playbook
	for _, f := range files {
		data, err := builtin.ReadFile("playbooks/" + f.Name())
		if err != nil {
			return nil, err
		}
		p, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		all = append(all, p)
	}
	return all, nil
}

// Blockers lists what stops the opt-out from running unattended: a CAPTCHA,
// which Delistd never solves or works around, or an action it does not know.
func (p Playbook) Blockers() []string {
	var found []string
	add := func(s string) {
		if !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	for a := range p.optOut() {
		if a.usesCaptcha() {
			add("the form has a CAPTCHA")
		} else if !slices.Contains(supported, a.Type) {
			add(fmt.Sprintf("unknown action %q", a.Type))
		}
	}
	return found
}

// NeedsListing reports whether the opt-out needs the person's listing found
// first, because the form asks for its URL or the click is on its row.
func (p Playbook) NeedsListing() bool {
	for a := range p.optOut() {
		for _, e := range a.Elements {
			if e.Type == "profileUrl" || len(e.Parent) > 0 {
				return true
			}
		}
	}
	return false
}

// OptOut is the opt-out's actions in order, without the nested ones.
func (p Playbook) OptOut() []Action {
	var all []Action
	for _, s := range p.Steps {
		if isFormOptOut(s) {
			all = append(all, s.Actions...)
		}
	}
	return all
}

func isFormOptOut(s Step) bool { return s.Type == "optOut" && s.OptOutType == "formOptOut" }

// optOut yields every action of the opt-out, nested ones included.
func (p Playbook) optOut() func(yield func(Action) bool) {
	return func(yield func(Action) bool) {
		for _, s := range p.Steps {
			if isFormOptOut(s) && !walk(s.Actions, yield) {
				return
			}
		}
	}
}

func walk(actions []Action, yield func(Action) bool) bool {
	for _, a := range actions {
		if !yield(a) || !walk(a.Actions, yield) {
			return false
		}
	}
	return true
}

func (a Action) usesCaptcha() bool {
	if captchaMark.MatchString(a.Type) || captchaMark.MatchString(a.Script) {
		return true
	}
	return slices.ContainsFunc(a.Expectations, func(e Expectation) bool { return captchaMark.MatchString(e.Selector) })
}
