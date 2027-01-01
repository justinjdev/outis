// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/justinjdev/outis/internal/broker"
	"gopkg.in/yaml.v3"
)

// pageOK is ValidateNavigation without the DNS lookup.
func pageOK(t *testing.T, p URLPolicy, raw string) bool {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return p.allowsHost(u.Hostname()) && p.pageAllowed(u)
}

func catalogForms(t *testing.T) map[string]broker.Broker {
	t.Helper()
	raw, err := os.ReadFile("../../data/brokers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var db broker.BrokerDatabase
	if err := yaml.Unmarshal(raw, &db); err != nil {
		t.Fatal(err)
	}
	forms := map[string]broker.Broker{}
	for _, b := range db.Brokers {
		if b.OptOutURL != "" {
			forms[b.ID] = b
		}
	}
	if len(forms) < 1000 {
		t.Fatalf("only %d forms read from the broker list", len(forms))
	}
	return forms
}

func TestSharedFormHostRefusesAnotherCompanysForm(t *testing.T) {
	forms := catalogForms(t)
	for _, tc := range []struct{ name, approved, other string }{
		{"Google Forms ID is the fourth segment", "civis-analytics", "purecars-technologies"},
		{"PrivacyPillar tenant is in the query", "malvern-media", "multimedia-lists"},
		{"Superset tenant is in the query, at the root", "gather-analytics-llc", "swarm-holdings-inc"},
		{"OneTrust account used by two companies", "i360", "national-opinion-institute"},
		{"OneTrust static form in a shared account", "zeta-global", "disqus"},
		{"Termly form ID", "01advertising", "displaylogix"},
	} {
		a, b := forms[tc.approved], forms[tc.other]
		if a.ID == "" || b.ID == "" {
			t.Fatalf("%s: broker missing from the list", tc.name)
		}
		p := NewURLPolicy(a.Website, a.OptOutURL)
		if !pageOK(t, p, a.OptOutURL) {
			t.Errorf("%s: %s can't open its own form", tc.name, a.ID)
		}
		if pageOK(t, p, b.OptOutURL) {
			t.Errorf("%s: %s accepts the form of %s", tc.name, a.ID, b.ID)
		}
	}
	// these hosts have one broker in the list, but other customers
	for id, other := range map[string]string{
		"advisortarget": "https://app.smartsheet.com/b/form/00000000000000000000000000000000",
		"modernize":     "https://privacy-central.securiti.ai/#/dsr/00000000-0000-0000-0000-000000000000",
		"deepseek":      "https://app.prighter.com/portal/another-company",
		"plunge":        "https://share.hsforms.com/1AAAAAAAAAAAAAAAAAAAAAAAAAAA",
	} {
		b := forms[id]
		p := NewURLPolicy(b.Website, b.OptOutURL)
		if !pageOK(t, p, b.OptOutURL) {
			t.Errorf("%s can't open its own form", id)
		}
		if pageOK(t, p, other) {
			t.Errorf("%s accepts %s", id, other)
		}
	}
}

// Every form in the list, against every other: a form on a host outside the
// broker's own domain never accepts a different entry's form.
func TestNoCatalogFormAcceptsAnotherCompanysForm(t *testing.T) {
	forms := catalogForms(t)
	byHost := map[string][]broker.Broker{}
	page := map[string]string{} // entries that list the same page share one form
	for id, b := range forms {
		u, err := url.Parse(b.OptOutURL)
		if err != nil {
			t.Fatal(err)
		}
		host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		byHost[host] = append(byHost[host], b)
		u.Scheme, u.Host, u.Path = "", host, strings.TrimSuffix(u.Path, "/")
		if !strings.HasPrefix(u.Fragment, "/") {
			u.Fragment = "" // a position on the page
		}
		q := u.Query()
		q.Del("ref") // says where the visitor came from
		u.RawQuery = q.Encode()
		page[id] = u.String()
	}
	pairs := 0
	for id, a := range forms {
		p := NewURLPolicy(a.Website, a.OptOutURL)
		if !pageOK(t, p, a.OptOutURL) {
			t.Errorf("%s can't open its own form %s", id, a.OptOutURL)
		}
		for _, host := range p.Domains {
			// on its own website, or its own domain outside the platforms, the
			// broker itself answers for the other entry
			if slices.Contains(BrokerDomains(a.Website, ""), host) || sameSite(host, a.Website) && !isSharedPlatform(host) {
				continue
			}
			for _, b := range byHost[host] {
				if page[b.ID] == page[id] {
					continue
				}
				pairs++
				if pageOK(t, p, b.OptOutURL) {
					t.Errorf("%s (%s) accepts the form of %s (%s)", id, a.OptOutURL, b.ID, b.OptOutURL)
				}
			}
		}
	}
	if pairs < 500 {
		t.Errorf("compared only %d pairs on shared hosts", pairs)
	}
}

func TestFormNextStepsStayAllowed(t *testing.T) {
	const tenant = "https://privacyportal.onetrust.com/webform/3d2d5e0c-bd98-46b8-906c-ede68a6f6a80"
	const form = tenant + "/dd119353-8970-4dbf-ac1d-b6406173c7bb"
	const google = "https://docs.google.com/forms/d/e/1FAIpQLSfvUYww9wEK9Y4F6VY3nQtm0bBS8QTdcDthet6WAKDYqnnwHA"
	const pillar = "https://privacyportal.privacypillar.com/dsar/form?formid=f1&orgid=o1&propid=p1&status=publish"
	const securiti = "https://privacy-central.securiti.ai/#/dsr/1b319101-f00c"
	for _, tc := range []struct {
		form, next string
		want       bool
	}{
		{form, form + "/done", true},
		{form, tenant + "/thank-you", true},
		{form, tenant + "/draft/00000000-0000-0000-0000-000000000000", false},
		{form, tenant + "/00000000-0000-0000-0000-000000000000.html", false},
		{google + "/viewform?usp=send_form", google + "/formResponse", true},
		{google + "/viewform", google + "/viewform?edit2=x&pageHistory=0,1", true},
		{google + "/viewform", google + "x/viewform", false},
		{google + "/viewform", google + "/../other/viewform", false},
		{pillar, "https://privacyportal.privacypillar.com/dsar/form?propid=p1&orgid=o1&formid=f1", true},
		{pillar, "https://privacyportal.privacypillar.com/dsar/form", false},
		{pillar, "https://privacyportal.privacypillar.com/dsar/form?formid=f1&orgid=other&propid=p1", false},
		{pillar, pillar + "&orgid=other", false},
		{pillar, pillar + "&OrgId=other", false},
		{pillar, pillar + "&x=1;orgid=other", false},
		{securiti, securiti + "/step-2", true},
		{securiti, "https://privacy-central.securiti.ai/", false},
		{"https://techtarget.zendesk.com/hc/en-us/requests/new?ticket_form_id=3600", "https://techtarget.zendesk.com/hc/en-us/requests/12", true},
		// a one-page app on a company's own host: its route names no form
		{"https://www.subjectaccess.uk.equifax.com/subjectaccess/#/dsar-landing-page", "https://www.subjectaccess.uk.equifax.com/subjectaccess/#/details", true},
		{"https://app.prighter.com/portal/deepseek/", "https://app.prighter.com/portal/deepseek", true},
		// the broker's own domain is not pinned, on any subdomain the list names
		{"https://optout.broker.example/form", "https://optout.broker.example/thanks", true},
		{"https://optout.broker.example/form", "https://www.broker.example/privacy", true},
	} {
		p := NewURLPolicy("https://www.broker.example", tc.form)
		if got := pageOK(t, p, tc.next); got != tc.want {
			t.Errorf("form %s, next %s: allowed = %v, want %v", tc.form, tc.next, got, tc.want)
		}
	}
	if p := NewURLPolicy("", form); pageOK(t, p, tenant+"/00000000-0000-0000-0000-000000000000") {
		t.Error("a broker without a website lost the pin")
	}
}

// The fragment can name the form, and Chrome reports it apart from the URL.
func TestFormPinInChrome(t *testing.T) {
	var other atomic.Int32
	s, origin := automationFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("orgid") == "2" {
			other.Add(1)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<a href="/?orgid=1#/dsr/1/next">Next step</a> <a href="/?orgid=2#/dsr/1">Other company</a> <a href="#/dsr/2">Other form</a>`)
	}))
	form := origin + "/?orgid=1#/dsr/1"
	u, err := url.Parse(form)
	if err != nil {
		t.Fatal(err)
	}
	s.policy.pins = map[string][]pagePin{u.Hostname(): {newPagePin(u.Hostname(), u)}}
	ctx := context.Background()
	snap, err := s.Open(ctx, form)
	if err != nil {
		t.Fatalf("the form itself: %v", err)
	}
	if snap, err = s.Act(ctx, snap.ID, controlRef(t, snap, "Next step"), "click", ""); err != nil || snap.Blocker != "" {
		t.Fatalf("next step of the form: %+v, %v", snap, err)
	}
	_, _ = s.Act(ctx, snap.ID, controlRef(t, snap, "Other company"), "click", "")
	if other.Load() != 0 {
		t.Error("another company's form was requested")
	}
	if err := chromedp.Do(s.b.ctx, chromedp.Navigate(form), chromedp.Navigate(origin+"/?orgid=1#/dsr/2")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Observe(ctx); err == nil {
		t.Error("another form's route was shown to the agent")
	}
}
