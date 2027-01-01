// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// The Firefox plugin in extension/, run in the test Chrome. Its scripts use
// nothing that only Firefox has; what only Firefox can show is tried by hand.

const extensionDir = "../../extension"

// fakePerson is who the forms are filled in for.
var fakePerson = []map[string]string{
	{"field": "full_name", "label": "Full name", "value": "Sample American"},
	{"field": "first_name", "label": "First name", "value": "Sample"},
	{"field": "last_name", "label": "Last name", "value": "American"},
	{"field": "email", "label": "Email", "value": "sample@example.invalid"},
	{"field": "address", "label": "Street address", "value": "1 Sample Street"},
	{"field": "city", "label": "City", "value": "Austin"},
	{"field": "state", "label": "State", "value": "Texas"},
	{"field": "zip_code", "label": "ZIP", "value": "78701"},
	{"field": "country", "label": "Country", "value": "United States", "code": "US"},
	{"field": "phone", "label": "Phone", "value": "+1 512 555 0100"},
	{"field": "date_of_birth", "label": "Date of birth", "value": "1990-04-05"},
}

type pluginReport struct {
	Filled, Offered []struct{ Field, Label string }
	Left            []struct{ Label, Reason string }
	Frames          int
}

func (r pluginReport) fields(offered bool) []string {
	list, out := r.Filled, []string{}
	if offered {
		list = r.Offered
	}
	for _, f := range list {
		out = append(out, f.Field)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (r pluginReport) reason(label string) string {
	for _, l := range r.Left {
		if strings.Contains(l.Label, label) {
			return l.Reason
		}
	}
	return ""
}

// plugin is a Chrome tab to run the plugin's scripts in.
type plugin struct {
	t   *testing.T
	b   *Browser
	url string
}

func newPlugin(t *testing.T) *plugin {
	t.Helper()
	b := requireChrome(t)
	t.Cleanup(b.Close)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "<p>elsewhere") }))
	t.Cleanup(other.Close)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page, err := os.ReadFile(filepath.Join("../mcpserver/demoforms", filepath.Base(r.URL.Path)+".html"))
		if err != nil {
			page = []byte(r.URL.Query().Get("html"))
		}
		_, _ = fmt.Fprint(w, "<!doctype html><title>Form</title>", strings.ReplaceAll(string(page), "{{other}}", other.URL))
	}))
	t.Cleanup(web.Close)
	return &plugin{t, b, web.URL}
}

func (p *plugin) open(url string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.b.ctx, p.b.config.Timeout)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.Navigate(url), chromedp.WaitReady("body")); err != nil {
		p.t.Fatal(err)
	}
}

func (p *plugin) form(name string) { p.t.Helper(); p.open(p.url + "/" + name) }

// eval runs js, which may return a promise, and decodes its result into out.
func (p *plugin) eval(js string, out any) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.b.ctx, p.b.config.Timeout)
	defer cancel()
	res, err := chromedp.Call(ctx, runtime.Evaluate, runtime.EvaluateParams{Expression: js, AwaitPromise: new(true), ReturnByValue: new(true)})
	if err != nil {
		p.t.Fatal(err)
	}
	if res.ExceptionDetails != nil {
		msg, _ := json.Marshal(res.ExceptionDetails)
		p.t.Fatalf("script failed: %s", msg)
	}
	if out != nil {
		if err := json.Unmarshal(res.Result.Value, out); err != nil {
			p.t.Fatalf("%s: %v", res.Result.Value, err)
		}
	}
}

func (p *plugin) script(name string) {
	p.t.Helper()
	js, err := os.ReadFile(filepath.Join(extensionDir, name))
	if err != nil {
		p.t.Fatal(err)
	}
	p.eval(string(js)+"\n;0", nil)
}

// fill presses the button once on the open page; only names the details clicked one by one.
func (p *plugin) fill(only ...string) (report pluginReport, raw string) {
	p.t.Helper()
	p.script("fields.js")
	person, _ := json.Marshal(fakePerson)
	which := "null"
	if len(only) > 0 {
		data, _ := json.Marshal(only)
		which = string(data)
	}
	p.eval("outisFill(document, "+string(person)+", "+which+").then(JSON.stringify)", &raw)
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		p.t.Fatal(err)
	}
	return report, raw
}

// values is what the page's fields hold, by name; empty ones are left out.
func (p *plugin) values() (v map[string]string) {
	p.t.Helper()
	p.eval(`Object.fromEntries([...document.querySelectorAll('input:not([type=checkbox]),select,textarea')].filter(e => e.value).map(e => [e.name, e.value]))`, &v)
	return v
}

func TestPluginFillsOnlyWhatItShould(t *testing.T) {
	p := newPlugin(t)
	const email = "sample@example.invalid"
	for name, want := range map[string]map[string]string{ // field name -> value; every other field stays empty
		"required":   {"first_name": "Sample", "last_name": "American", "email": email, "city": "Austin"},
		"unmarked":   {"name": "Sample American", "email": email},
		"hidden":     {"email": email},
		"others":     {"email": email},
		"conflict":   {},
		"sensitive":  {"email": email},
		"birth":      {"email": email},
		"states":     {"state_code": "TX", "state_name": "Texas"},
		"newsletter": {"optout_email": email},
		"two-forms":  {"first_name": "Sample", "last_name": "American", "email": email, "state": "Texas"},
		"limits":     {"phone": "5125550100", "state": "TX"},
	} {
		t.Run(name, func(t *testing.T) {
			p.form(name)
			p.fill()
			if got := p.values(); !maps.Equal(got, want) {
				t.Errorf("got %v\nwant %v", got, want)
			}
		})
	}
}

// Labels and names as real forms write them.
func TestPluginReadsLabels(t *testing.T) {
	p := newPlugin(t)
	for field, want := range map[string]string{ // one required field -> what it should hold
		`<label>E-mail Address*<input name=f></label>`:                                        "sample@example.invalid",
		`<label>Confirm email<input name=f></label>`:                                          "sample@example.invalid",
		`<label>First and last name<input name=f></label>`:                                    "Sample American",
		`<input name=f placeholder="Last Name">`:                                              "American",
		`<input name=f aria-label="Full legal name">`:                                         "Sample American",
		`<input name=f id=firstNameDSARElement>`:                                              "Sample",
		`<label>ZIP / Postal Code<input name=f></label>`:                                      "78701",
		`<label>Country of residence<select name=f><option>Canada<option>USA</select></label>`: "USA",
		`<label>State<select name=f><option value=1>CA - California<option value=2>TX - Texas</select></label>`: "2",
		`<label>Mobile number<input name=f type=tel></label>`:                                 "+1 512 555 0100",
		`<label>Address line 1<input name=f></label>`:                                         "1 Sample Street",
		`<label>Address line 2<input name=f></label>`:                                         "",
		`<label>Previous address<input name=f></label>`:                                       "",
		`<label>Maiden name<input name=f></label>`:                                            "",
		`<label>Name of the website<input name=f></label>`:                                    "",
		`<label>Email<input name=f id=agent_email></label>`:                                   "",
		`<label>Status<input name=f></label>`:                                                 "",
		`<label>Statement<textarea name=f></textarea></label>`:                                "",
		`<label>User name<input name=f></label>`:                                              "",
		`<label>IP address<input name=f></label>`:                                             "",
	} {
		field = strings.NewReplacer("name=f", "name=f required").Replace(field)
		p.open(p.url + "/page?html=" + strings.NewReplacer(" ", "%20", "#", "%23", "+", "%2B", "&", "%26").Replace("<form>"+field+"</form>"))
		before := p.values()["f"]
		p.fill()
		if got := p.values()["f"]; got != want && (want != "" || got != before) {
			t.Errorf("%s\n got %q, want %q", field, got, want)
		}
	}
}

func TestPluginOffersTheRest(t *testing.T) {
	p := newPlugin(t)
	p.form("required")
	report, _ := p.fill()
	if got := report.fields(true); !slices.Equal(got, []string{"address", "phone"}) {
		t.Errorf("offered %v", got)
	}
	if got := report.fields(false); !slices.Equal(got, []string{"city", "email", "first_name", "last_name"}) {
		t.Errorf("filled %v", got)
	}
	p.form("required")
	p.fill("phone")
	if got := p.values(); !maps.Equal(got, map[string]string{"phone": "+1 512 555 0100"}) {
		t.Errorf("asked for the phone only: %v", got)
	}

	p.form("birth")
	report, _ = p.fill()
	if got := report.fields(true); !slices.Equal(got, []string{"date_of_birth"}) || report.reason("advertising ID") != "advertising-id" {
		t.Errorf("birth: %+v", report)
	}
	if p.fill("date_of_birth"); p.values()["birth"] != "1990-04-05" {
		t.Errorf("date of birth, asked for: %v", p.values())
	}
}

func TestPluginReportsWhatItLeft(t *testing.T) {
	p := newPlugin(t)
	p.form("sensitive")
	report, _ := p.fill()
	for _, label := range []string{"Social Security", "Passport", "Code from", "Card number", "Photo", "Password"} {
		if got := report.reason(label); got != "yours" {
			t.Errorf("%s: %q", label, got)
		}
	}
	if len(report.Offered) != 0 {
		t.Errorf("offers %v", report.Offered)
	}
	for form, want := range map[string][2]string{
		"limits": {"First name", "too-long"}, "rebuild": {"First name", "did-not-stick"}, "required": {"Request type", "choice"}, "others": {"Relative", "other"},
		"conflict": {"Phone", "unclear"},
	} {
		p.form(form)
		if report, _ = p.fill(); report.reason(want[0]) != want[1] {
			t.Errorf("%s: %+v, want %v", form, report, want)
		}
	}
	p.form("frame")
	if report, _ = p.fill(); report.Frames != 1 || len(report.Filled) != 0 {
		t.Errorf("frame: %+v", report)
	}
	p.form("unmarked")
	p.eval(`document.querySelector('[name=email]').value = 'mine@example.invalid'`, nil)
	if report, _ = p.fill(); report.reason("E-mail") != "has-value" || p.values()["email"] != "mine@example.invalid" {
		t.Errorf("text that was there: %+v %v", report, p.values())
	}
	// Pressing again changes nothing and still says what is filled in.
	p.form("required")
	p.fill()
	if report, _ = p.fill(); len(report.fields(false)) != 4 || report.reason("Email") != "" {
		t.Errorf("second press: %+v", report)
	}
}

func TestPluginReportHoldsNoValues(t *testing.T) {
	p := newPlugin(t)
	for _, form := range []string{"required", "birth", "two-forms", "limits"} {
		p.form(form)
		_, raw := p.fill()
		for _, d := range fakePerson {
			if d["field"] != "country" && strings.Contains(raw, d["value"]) {
				t.Errorf("%s: the report holds the %s", form, d["field"])
			}
		}
	}
}

// The plugin has its own copy of the assistant's rule; both must refuse these.
func TestPluginRefusesTheSameFieldsAsTheAssistant(t *testing.T) {
	p := newPlugin(t)
	var html strings.Builder
	n := 0
	for _, attr := range []string{"type=password", "type=file", "autocomplete=one-time-code", "autocomplete=current-password", "autocomplete=new-password", "name=otp", "name=passcode", "id=ssn", "name=passport", "name=nationalid", "name=national-id", "name=idnumber", "name=id_number"} {
		n++
		fmt.Fprintf(&html, "<label>Email %d<input required %s></label>", n, attr)
	}
	p.open(p.url + "/page?html=" + strings.ReplaceAll(html.String(), " ", "%20"))
	report, _ := p.fill()
	yours := 0
	for _, l := range report.Left {
		if l.Reason == "yours" {
			yours++
		}
	}
	if yours != n || len(report.Filled) != 0 {
		t.Errorf("%d of %d refused: %+v", yours, n, report)
	}
	var snap Snapshot
	p.eval(observeAutomationJS, &snap)
	if !snap.SensitiveControls || len(snap.Controls) != n {
		t.Errorf("the assistant's rule: %+v", snap)
	}
	p.eval(`document.querySelectorAll('input:not([type=file])').forEach(e => e.value = 'secret')`, nil)
	p.eval(observeAutomationJS, &snap)
	for _, c := range snap.Controls {
		if c.Value != "" {
			t.Errorf("the assistant reads %s, which the plugin refuses: one of the two rules changed", c.Label)
		}
	}
}
