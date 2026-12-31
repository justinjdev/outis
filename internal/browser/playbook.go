// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/playbook"
)

// PlaybookOutcome is how far a playbook got.
type PlaybookOutcome string

const (
	PlaybookReady     PlaybookOutcome = "ready"     // filled in, not submitted
	PlaybookSubmitted PlaybookOutcome = "submitted" // the page showed the playbook's confirmation
	// PlaybookUnverified: submit was clicked but the confirmation never showed.
	// The request may have gone, so it must not be sent again unasked.
	PlaybookUnverified PlaybookOutcome = "unverified"
	PlaybookBlocked    PlaybookOutcome = "blocked" // a CAPTCHA; nothing was sent
)

// PlaybookField is one form field the playbook filled in.
type PlaybookField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// PlaybookResult is what a playbook did on the page.
type PlaybookResult struct {
	Outcome        PlaybookOutcome
	Detail         string          // why it is unverified or blocked
	Fields         []PlaybookField // what was, or would be, sent
	ScreenshotPath string
}

const pollEvery = 200 * time.Millisecond

// Variables so tests can shorten them.
var (
	expectWait  = 15 * time.Second // most the form gets to show up
	confirmWait = 20 * time.Second // most a submitted form gets to show its confirmation
)

// RunPlaybook fills in a playbook's opt-out form and, if submit is set, sends
// it once. An error means submit was never clicked.
func (b *Browser) RunPlaybook(p playbook.Playbook, brokerID string, submit bool) (*PlaybookResult, error) {
	if b.config.UserAgent != "" {
		return nil, errors.New("playbooks run with Chrome's own user agent, not a set one")
	}
	plan, err := planPlaybook(p, b.profile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.URL, err)
	}
	b.SetAllowedDomains(plan.hosts)
	if err := b.start(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(b.ctx, b.config.Timeout)
	defer cancel()

	res := &PlaybookResult{}
	var before []PlaybookField
	touched := false
	for _, a := range plan.before {
		// personal data only goes into the playbook's own site, and never
		// into a page that asks for a human
		if !touched && (a.Type == "fillForm" || a.Type == "executeScript") {
			if ok, err := b.clearToType(ctx, res); err != nil || !ok {
				return res, err
			}
			if before, err = formFields(ctx, plan.submit); err != nil {
				return nil, err
			}
			touched = true
		}
		if err := b.playbookAction(ctx, a, plan); err != nil {
			// a missing form is often a human check served in its place
			if ok, checkErr := b.clearToType(ctx, res); checkErr == nil && !ok {
				return res, nil
			}
			return nil, fmt.Errorf("%s: %w", p.URL, err)
		}
	}
	b.settle(ctx, afterFillWait)

	after, err := formFields(ctx, plan.submit)
	if err != nil {
		return nil, err
	}
	for _, f := range after {
		if !slices.Contains(before, f) {
			res.Fields = append(res.Fields, f)
		}
	}
	// a playbook's script skips a field the site has renamed without an error
	var lost []string
	for name, value := range plan.details {
		if !slices.ContainsFunc(res.Fields, func(f PlaybookField) bool { return strings.Contains(f.Value, value) }) {
			lost = append(lost, name)
		}
	}
	if len(lost) > 0 {
		slices.Sort(lost)
		return nil, fmt.Errorf("%s: the form did not take %s; the site may have changed", p.URL, strings.Join(lost, ", "))
	}
	if ok, err := b.clearToType(ctx, res); err != nil || !ok {
		return res, err
	}
	if b.config.ScreenshotDir != "" {
		res.ScreenshotPath, _ = b.takeScreenshot(ctx, brokerID, "playbook_filled")
	}
	if shown, err := allMet(ctx, plan.confirm); err != nil {
		return nil, err
	} else if shown {
		return nil, fmt.Errorf("%s: the page already looks confirmed, so a submission could not be checked", p.URL)
	}
	if !submit {
		res.Outcome = PlaybookReady
		return res, nil
	}
	if err := waitUntil(ctx, clickTimeout, func() (bool, error) { return countMatches(ctx, plan.submit, "visible") }); err != nil {
		return nil, fmt.Errorf("%s: no usable submit button: %w", p.URL, err)
	}

	// From here on the request may have gone, so nothing returns an error.
	res.Outcome = PlaybookUnverified
	sent, cancelSent := context.WithTimeout(b.ctx, clickTimeout+confirmWait)
	defer cancelSent()
	clickCtx, cancelClick := context.WithTimeout(sent, clickTimeout)
	clickErr := chromedp.Do(clickCtx, chromedp.Click(plan.submit, chromedp.NodeVisible))
	cancelClick()
	waitErr := waitUntil(sent, confirmWait, func() (bool, error) { return allMet(sent, plan.confirm) })
	if b.config.ScreenshotDir != "" {
		_, _ = b.takeScreenshot(sent, brokerID, "playbook_submitted")
	}
	switch {
	case waitErr == nil:
		res.Outcome = PlaybookSubmitted
	case clickErr != nil:
		res.Detail = fmt.Sprintf("clicking submit did not finish: %v", clickErr)
	default:
		res.Detail = "the site did not show its confirmation after submit"
	}
	return res, nil
}

// playbookPlan is a playbook checked and split around its one submit click.
type playbookPlan struct {
	before  []playbook.Action
	submit  string // selector
	confirm []playbook.Expectation
	hosts   []string
	details map[string]string // the profile values the form must end up holding
}

var (
	profileUse = regexp.MustCompile(`userProfile\.(\w+)`)
	stateCode  = regexp.MustCompile(`^[A-Z]{2}$`)
)

// CheckPlaybook says why a playbook cannot run for this profile, or nil.
func CheckPlaybook(p playbook.Playbook, profile *config.Profile) error {
	_, err := planPlaybook(p, profile)
	return err
}

// planPlaybook refuses, before anything is opened, a playbook that cannot run
// unattended or that needs a detail the profile lacks.
func planPlaybook(p playbook.Playbook, profile *config.Profile) (*playbookPlan, error) {
	if blockers := p.Blockers(); len(blockers) > 0 {
		return nil, errors.New(strings.Join(blockers, "; "))
	}
	if p.NeedsListing() {
		return nil, errors.New("needs your listing on the site found first, which is not supported yet")
	}
	known := map[string]string{
		"email": profile.Email, "firstName": profile.FirstName, "lastName": profile.LastName,
		"city": profile.City, "state": strings.ToUpper(strings.TrimSpace(profile.State)),
	}
	plan := &playbookPlan{details: map[string]string{}}
	need := func(name string) error {
		value, ok := known[name]
		if !ok {
			return fmt.Errorf("the form wants %q, which is not supported", name)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return fmt.Errorf("your profile has no %s", name)
		}
		if name == "state" && !stateCode.MatchString(value) {
			return fmt.Errorf("your profile's state must be its two-letter code, not %q", value)
		}
		plan.details[name] = value
		return nil
	}

	for _, a := range p.OptOut() {
		if plan.submit != "" && a.Type != "expectation" {
			return nil, fmt.Errorf("a %s after the submit click is not supported", a.Type)
		}
		switch a.Type {
		case "navigate":
			u, err := url.Parse(a.URL)
			if err != nil || strings.Contains(a.URL, "${") {
				return nil, fmt.Errorf("cannot use the address %q", a.URL)
			}
			plan.hosts = append(plan.hosts, u.Hostname())
		case "generateEmail": // DuckDuckGo makes a relay address here; the profile's own is used
			continue
		case "fillForm":
			for _, e := range a.Elements {
				if err := need(e.Type); err != nil {
					return nil, err
				}
			}
		case "executeScript":
			for _, m := range profileUse.FindAllStringSubmatch(a.Script, -1) {
				if err := need(m[1]); err != nil {
					return nil, err
				}
			}
		case "expectation":
			if len(a.Actions) > 0 {
				return nil, errors.New("an expectation with actions of its own is not supported")
			}
			for _, e := range a.Expectations {
				if !slices.Contains([]string{"element", "text", "url"}, e.Type) {
					return nil, fmt.Errorf("a %q expectation is not supported", e.Type)
				}
			}
			if plan.submit != "" {
				plan.confirm = append(plan.confirm, a.Expectations...)
				continue
			}
		case "click":
			if len(a.Elements) != 1 {
				return nil, errors.New("a click on more than one control is not supported")
			}
			plan.submit = a.Elements[0].Selector
			continue
		default:
			return nil, fmt.Errorf("a %s step is not supported yet", a.Type)
		}
		plan.before = append(plan.before, a)
	}
	if plan.submit == "" || len(plan.confirm) == 0 {
		return nil, errors.New("has no submit click followed by a confirmation, so a submission could not be checked")
	}
	return plan, nil
}

// clearToType reports whether personal data may be typed into, or sent from,
// the page as it stands: on the playbook's site and without a CAPTCHA, which
// is noted in res.
func (b *Browser) clearToType(ctx context.Context, res *PlaybookResult) (bool, error) {
	landed, err := chromedp.Run(ctx, chromedp.Location())
	if err != nil {
		return false, err
	}
	if err := b.checkAllowed(landed); err != nil {
		return false, fmt.Errorf("redirected off the form's site: %w", err)
	}
	found, err := b.detectCaptcha(ctx)
	if err != nil {
		return false, err
	}
	if found.IsCaptchaBlocking() {
		res.Outcome, res.Detail = PlaybookBlocked, found.GetCaptchaDescription()
		return false, nil
	}
	return true, nil
}

func (b *Browser) playbookAction(ctx context.Context, a playbook.Action, plan *playbookPlan) error {
	switch a.Type {
	case "navigate":
		if err := b.checkAllowed(a.URL); err != nil {
			return err
		}
		if err := chromedp.Do(ctx, chromedp.Navigate(a.URL)); err != nil {
			return fmt.Errorf("opening the form: %w", err)
		}
		b.settle(ctx, dynamicContentWait)
	case "expectation":
		if err := waitUntil(ctx, expectWait, func() (bool, error) { return allMet(ctx, a.Expectations) }); err != nil {
			return fmt.Errorf("the form does not look as expected: %w", err)
		}
	case "fillForm":
		for _, e := range a.Elements {
			ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](call(setFieldJS, a.Selector, e.Selector, plan.details[e.Type])))
			if err != nil {
				return fmt.Errorf("filling in %s: %w", e.Type, err)
			}
			if !ok {
				return fmt.Errorf("the form has no single %s field", e.Type)
			}
		}
	case "executeScript":
		// a script gets the details it names and nothing else of the profile
		details := map[string]string{}
		for _, m := range profileUse.FindAllStringSubmatch(a.Script, -1) {
			details[m[1]] = plan.details[m[1]]
		}
		js := fmt.Sprintf("(function(root, userProfile) {%s\n; })(document, %s); true", a.Script, jsArg(details))
		if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](js)); err != nil {
			return fmt.Errorf("running the playbook's script: %w", err)
		}
	}
	return nil
}

// allMet reports whether every expectation holds on the page right now.
func allMet(ctx context.Context, all []playbook.Expectation) (bool, error) {
	for _, e := range all {
		var ok bool
		var err error
		switch e.Type {
		case "url":
			var at string
			at, err = chromedp.Run(ctx, chromedp.Location())
			// a sign-in page can carry the expected address in its query
			if !strings.Contains(e.Expect, "?") {
				at, _, _ = strings.Cut(at, "?")
				at, _, _ = strings.Cut(at, "#")
			}
			ok = strings.Contains(at, e.Expect)
		case "text":
			ok, err = chromedp.Run(ctx, chromedp.Evaluate[bool](call(hasTextJS, e.Selector, e.Expect)))
		default:
			ok, err = countMatches(ctx, e.Selector, "any")
		}
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// waitUntil polls ok until it holds or limit passes. Errors are polled past,
// because the page can be replaced in the middle of a check.
func waitUntil(ctx context.Context, limit time.Duration, ok func() (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var last error
	for {
		done, err := ok()
		if done && err == nil {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			if last != nil {
				return last
			}
			return fmt.Errorf("not there after %s", limit)
		case <-time.After(pollEvery):
		}
	}
}

// findJS lists what a playbook selector, CSS or XPath, matches under root.
const findJS = `const find = (sel, root) => {
	if (!/^[.(]*\/\//.test(sel)) return Array.from(root.querySelectorAll(sel));
	const hits = document.evaluate(sel, root, null, XPathResult.ORDERED_NODE_SNAPSHOT_TYPE, null);
	return Array.from({length: hits.snapshotLength}, (_, i) => hits.snapshotItem(i));
};`

const (
	// matchJS: "any" wants a match, "visible" wants exactly one that shows.
	matchJS = `(sel, want) => {
	const hits = find(sel, document);
	return want === 'any' ? hits.length > 0 : hits.length === 1 && hits[0].getClientRects().length > 0 && !hits[0].disabled;
}`
	hasTextJS  = `(sel, text) => find(sel, document).some((e) => (e.textContent || '').includes(text))`
	setFieldJS = `(form, sel, value) => {
	const forms = form ? find(form, document) : [document];
	if (forms.length !== 1) return false;
	const hits = find(sel, forms[0]);
	if (hits.length !== 1) return false;
	hits[0].focus();
	hits[0].value = value;
	for (const type of ['input', 'change']) hits[0].dispatchEvent(new Event(type, {bubbles: true}));
	return hits[0].value === value;
}`
	fieldsJS = `(sel) => {
	const hits = find(sel, document);
	const form = hits.length === 1 && hits[0].closest('form');
	if (!form) return null;
	return Array.from(new FormData(form)).filter((f) => typeof f[1] === 'string').map((f) => ({name: f[0], value: f[1]}));
}`
)

func countMatches(ctx context.Context, selector, want string) (bool, error) {
	return chromedp.Run(ctx, chromedp.Evaluate[bool](call(matchJS, selector, want)))
}

// formFields reads what the form behind the submit control would send.
func formFields(ctx context.Context, submit string) ([]PlaybookField, error) {
	fields, err := chromedp.Run(ctx, chromedp.Evaluate[[]PlaybookField](call(fieldsJS, submit)))
	if err != nil {
		return nil, fmt.Errorf("reading the form: %w", err)
	}
	if fields == nil {
		return nil, errors.New("the form has no single submit button")
	}
	return fields, nil
}

// call is a script that applies the function fn, which may use find, to args.
func call(fn string, args ...string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = jsArg(a)
	}
	return fmt.Sprintf("(() => { %s return (%s)(%s); })()", findJS, fn, strings.Join(quoted, ", "))
}

// jsArg is v as a JavaScript literal; strings and maps of them always marshal.
func jsArg(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}
