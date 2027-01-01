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
	"net/url"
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
		`<label>E-mail Address*<input name=f></label>`:                                                          "sample@example.invalid",
		`<label>Confirm email<input name=f></label>`:                                                            "sample@example.invalid",
		`<label>First and last name<input name=f></label>`:                                                      "Sample American",
		`<input name=f placeholder="Last Name">`:                                                                "American",
		`<input name=f aria-label="Full legal name">`:                                                           "Sample American",
		`<input name=f id=firstNameDSARElement>`:                                                                "Sample",
		`<label>ZIP / Postal Code<input name=f></label>`:                                                        "78701",
		`<label>Country of residence<select name=f><option>Canada<option>USA</select></label>`:                  "USA",
		`<label>State<select name=f><option value=1>CA - California<option value=2>TX - Texas</select></label>`: "2",
		`<label>Mobile number<input name=f type=tel></label>`:                                                   "+1 512 555 0100",
		`<label>Address line 1<input name=f></label>`:                                                           "1 Sample Street",
		`<label>Address line 2<input name=f></label>`:                                                           "",
		`<label>Previous address<input name=f></label>`:                                                         "",
		`<label>Maiden name<input name=f></label>`:                                                              "",
		`<label>Name of the website<input name=f></label>`:                                                      "",
		`<label>Email<input name=f id=agent_email></label>`:                                                     "",
		`<label>Status<input name=f></label>`:                                                                   "",
		`<label>Statement<textarea name=f></textarea></label>`:                                                  "",
		`<label>User name<input name=f></label>`:                                                                "",
		`<label>IP address<input name=f></label>`:                                                               "",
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

// background starts the plugin's background script with the stand-in for
// Firefox and the connected Outis given ("" for none).
func (p *plugin) background(outis string) {
	p.t.Helper()
	p.open(p.url + "/page?html=background")
	js, err := os.ReadFile("testdata/plugin-browser.js")
	if err != nil {
		p.t.Fatal(err)
	}
	p.eval(string(js)+"\nglobalThis.browser = standIn(); 0", nil)
	p.script("places.js")
	p.script("background.js")
	if outis != "" {
		p.eval(`browser.permissions.request({origins: [new URL(`+quote(outis)+`).protocol + '//' + new URL(`+quote(outis)+`).hostname + '/*']}).then(() => browser.send({type: 'connect', origin: `+quote(outis)+`}))`, nil)
	}
}

func quote(s string) string { data, _ := json.Marshal(s); return string(data) }

// handover is what a sheet sends; change edits it before it goes.
func handover(change string) string {
	details, _ := json.Marshal(fakePerson)
	return `(() => { const form = {format: 1, sheet: 'http://192.168.1.20:8080/forms/spokeo?profile=sam', broker: 'spokeo', company: 'Spokeo', profile: 'sam', person: 'Sam', url: 'https://spokeo.example/optout', expected: [{origin: 'https://spokeo.example'}], details: ` + string(details) + `}; ` + change + `; return {type: 'open', form}; })()`
}

const testOutis = "http://192.168.1.20:8080"

func TestPluginPlace(t *testing.T) {
	p := newPlugin(t)
	p.script("places.js")
	const docs = `[{"origin":"https://docs.google.com","path":"/forms/d/e/A"}]`
	for _, c := range []struct{ url, expected, outis, want string }{
		{"https://docs.google.com/forms/d/e/A/viewform", docs, testOutis, "expected"},
		{"https://docs.google.com/forms/d/e/A", docs, testOutis, "expected"},
		{"https://docs.google.com/forms/d/e/A/", docs, testOutis, "expected"},
		{"https://docs.google.com/forms/d/e/AB", docs, testOutis, "other"},
		{"https://docs.google.com/forms/d/e/B", docs, testOutis, "other"},
		{"https://docs.google.com/forms/d/e/A%2F..%2FB", docs, testOutis, "other"},
		{"https://docs.google.com.evil.example/forms/d/e/A", docs, testOutis, "other"},
		{"https://docs.google.com@evil.example/forms/d/e/A", docs, testOutis, "other"},
		{"https://docs.google.com:8443/forms/d/e/A", docs, testOutis, "other"},
		{"https://acme.example/any/page?x=1#y", `[{"origin":"https://acme.example"}]`, testOutis, "expected"},
		{"https://host.example/f/?id=7&lang=en", `[{"origin":"https://host.example","path":"/f","query":{"id":"7"}}]`, testOutis, "expected"},
		{"https://host.example/f?id=8", `[{"origin":"https://host.example","path":"/f","query":{"id":"7"}}]`, testOutis, "other"},
		{"https://host.example/f", `[{"origin":"https://host.example","path":"/f","query":{"id":"7"}}]`, testOutis, "other"},
		{"https://host.example/#/acme/form", `[{"origin":"https://host.example","path":"/","route":"/acme"}]`, testOutis, "expected"},
		{"https://host.example/#/acme2", `[{"origin":"https://host.example","path":"/","route":"/acme"}]`, testOutis, "other"},
		{"https://host.example/", `[{"origin":"https://host.example","path":"/","route":"/acme"}]`, testOutis, "other"},
		{"https://host.example/two%20words/x", `[{"origin":"https://host.example","path":"/two words"}]`, testOutis, "expected"},
		{"http://acme.example/", `[{"origin":"http://acme.example"}]`, "http://localhost:8080", "insecure"},
		{"http://127.0.0.1:9/a", `[{"origin":"http://127.0.0.1:9"}]`, "http://localhost:8080", "expected"},
		{"http://127.0.0.1:9/a", `[{"origin":"http://127.0.0.1:10"}]`, "http://localhost:8080", "other"},
		{"http://127.0.0.1:9/a", `[{"origin":"http://127.0.0.1:9"}]`, testOutis, "insecure"},
		{"http://127.0.0.1.evil.example/", `[{"origin":"http://127.0.0.1.evil.example"}]`, "http://localhost:8080", "insecure"},
		{"about:blank", docs, testOutis, "insecure"},
		{"", docs, testOutis, "insecure"},
	} {
		var got string
		p.eval(fmt.Sprintf("outisPlace(%s, %s, %s)", quote(c.url), c.expected, quote(c.outis)), &got)
		if got != c.want {
			t.Errorf("%s with %s, Outis at %s: %s, want %s", c.url, c.expected, c.outis, got, c.want)
		}
	}
}

func TestPluginConnects(t *testing.T) {
	p := newPlugin(t)
	p.background("")
	var got struct {
		Denied, Panel, Later any
		Allowed              []string
		Outis                string
		Scripts              []struct {
			ID      string
			Matches []string
		}
		Ran, Broken int
		After       any
	}
	p.eval(`(async () => {
		const out = {};
		browser.open = [{id: 1, url: 'http://192.168.1.20:8080/forms'}, {id: 2, url: 'http://192.168.1.20:9090/'}];
		out.denied = (await browser.send({type: 'connect', origin: 'http://192.168.1.20:8080'})).ok;
		browser.allowed = ['http://192.168.1.20/*'];
		out.panel = (await browser.send({type: 'connect', origin: 'http://192.168.1.20:8080'})).ok;
		out.ran = browser.ran.filter((r) => r.target.tabId === 1).length - browser.ran.filter((r) => r.target.tabId !== 1).length;
		// Firefox closed the panel with its question, so only the event tells.
		await browser.storage.session.set({connecting: 'https://outis.home'});
		browser.allowed.push('https://outis.home/*');
		await browser.permissions.onAdded.fire({origins: ['https://outis.home/*']});
		await browser.runtime.onStartup.fire();
		await browser.runtime.onInstalled.fire({});
		out.later = (await browser.send({type: 'state', tabId: 1})).outis;
		out.allowed = browser.allowed; out.outis = browser.storage.local.data.outis; out.scripts = browser.scripts;
		browser.allowed = []; // taken back in Firefox's settings
		out.after = (await browser.send({type: 'state', tabId: 1})).outis;
		return out;
	})()`, &got)
	if got.Denied != false || got.Panel != true || got.Ran != 1 {
		t.Errorf("from the panel: %+v", got)
	}
	if got.Later != "https://outis.home" || got.Outis != "https://outis.home" || !slices.Equal(got.Allowed, []string{"https://outis.home/*"}) {
		t.Errorf("another Outis does not replace the first: %+v", got)
	}
	if len(got.Scripts) != 1 || !slices.Equal(got.Scripts[0].Matches, []string{"https://outis.home/*"}) {
		t.Errorf("registered: %+v", got.Scripts)
	}
	if got.After != nil {
		t.Errorf("still connected without the permission: %v", got.After)
	}
}

func TestPluginHandsOverOnlyFromTheConnectedOutis(t *testing.T) {
	p := newPlugin(t)
	for _, c := range []struct{ name, from, change, problem string }{
		{"connected", testOutis, "", ""},
		{"another port", "http://192.168.1.20:9090", "", "not-connected"},
		{"another site", "https://spokeo.example", "", "not-connected"},
		{"format 2", testOutis, "form.format = 2", "format"},
		{"plain http", testOutis, "form.url = 'http://spokeo.example/optout'", "insecure"},
		{"a script as address", testOutis, "form.url = 'javascript:alert(1)'", "insecure"},
	} {
		p.background(testOutis)
		var got struct {
			Answer struct {
				OK      bool
				Problem string
			}
			Opened []struct {
				URL         string
				OpenerTabID int
			}
			Session map[string]any
			Hello   struct{ Connected bool }
		}
		p.eval(`(async () => ({
			answer: await browser.send(`+handover(c.change)+`, `+quote(c.from+"/forms/spokeo")+`, 7), opened: browser.open, session: browser.storage.session.data,
			hello: await browser.send({type: 'hello'}, `+quote(c.from+"/forms")+`, 7),
		}))()`, &got)
		if got.Answer.OK != (c.problem == "") || got.Answer.Problem != c.problem || got.Hello.Connected != (c.from == testOutis) {
			t.Errorf("%s: %+v", c.name, got)
		}
		if c.problem != "" && (len(got.Opened) > 0 || len(got.Session) > 0) {
			t.Errorf("%s: opened %v, kept %v", c.name, got.Opened, got.Session)
		}
		if c.problem == "" && (len(got.Opened) != 1 || got.Opened[0].URL != "https://spokeo.example/optout" || len(got.Session) != 2) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}

	// A page can't act as the panel, not even Outis itself.
	p.background(testOutis)
	var answers []any
	p.eval(`(async () => { await browser.send(`+handover("")+`, '`+testOutis+`/forms/spokeo', 7);
		return Promise.all(['https://spokeo.example/', '`+testOutis+`/'].map((url) => browser.send({type: 'state', tabId: 100}, url, 100))); })()`, &answers)
	for _, a := range answers {
		if data, _ := json.Marshal(a); strings.Contains(string(data), `"form"`) || strings.Contains(string(data), `"outis"`) {
			t.Errorf("a page was told %s", data)
		}
	}
}

// pluginForm is which form each of the tabs has, "" for none.
const pluginFormsJS = `const forms = async (...tabs) => (await Promise.all(tabs.map((tabId) => browser.send({type: 'state', tabId})))).map((s) => s.form?.id ?? '');`

func TestPluginFollowsTabsOfTheForm(t *testing.T) {
	p := newPlugin(t)
	p.background(testOutis)
	var got []string
	p.eval(`(async () => { `+pluginFormsJS+`
		await browser.send(`+handover("")+`, '`+testOutis+`/forms/spokeo', 7);
		await browser.send(`+handover("form.broker = 'other'")+`, '`+testOutis+`/forms/other', 8);
		browser.stop();
		return 0; })()`, nil)
	p.script("background.js")
	p.eval(`(async () => { `+pluginFormsJS+`
		await browser.tabs.onCreated.fire({id: 20, openerTabId: 100});
		await browser.tabs.onCreated.fire({id: 21, openerTabId: 20});
		await browser.tabs.onCreated.fire({id: 22, openerTabId: 7});
		await browser.tabs.onCreated.fire({id: 23, openerTabId: 55});
		await browser.tabs.onCreated.fire({id: 24});
		return forms(100, 20, 21, 101, 22, 23, 24, 7); })()`, &got)
	if got[0] == "" || got[1] != got[0] || got[2] != got[0] || got[3] == "" || got[3] == got[0] {
		t.Errorf("tabs of the two forms: %q", got)
	}
	if rest := strings.Join(got[4:], ""); rest != "" {
		t.Errorf("tabs that are no form have one: %q", got[4:])
	}
}

func TestPluginForgets(t *testing.T) {
	p := newPlugin(t)
	p.background(testOutis)
	var got struct {
		One, Both, Late []string
		Session         [3]map[string]any
		Alarms          []float64
		Left            int
	}
	p.eval(`(async () => { `+pluginFormsJS+`
		const out = {session: []}, data = browser.storage.session.data, open = () => browser.send(`+handover("")+`, '`+testOutis+`/forms/spokeo', 7);
		await open();
		await browser.tabs.onCreated.fire({id: 20, openerTabId: 100});
		await browser.tabs.onRemoved.fire(100, {});
		out.one = await forms(100, 20);
		await browser.tabs.onRemoved.fire(20, {});
		out.both = await forms(100, 20);
		out.session.push(structuredClone(data));
		await open();
		out.alarms = Object.values(browser.alarmsSet).map((a) => (a.when - Date.now()) / 60000);
		for (const name of Object.keys(browser.alarmsSet)) await browser.alarms.onAlarm.fire({name});
		out.session.push(structuredClone(data));
		// The computer slept: the hour is over, but the alarm has not come yet.
		await open();
		const key = Object.keys(data).find((k) => k.startsWith('form:'));
		data[key].opened -= 61 * 60000;
		out.late = await forms(102);
		out.session.push(structuredClone(data));
		out.left = Object.keys(browser.alarmsSet).length;
		return out; })()`, &got)
	if got.One[0] != "" || got.One[1] == "" {
		t.Errorf("one of two tabs closed: %q", got.One)
	}
	if got.Both[1] != "" || got.Late[0] != "" {
		t.Errorf("still there: after closing %q, after an hour %q", got.Both, got.Late)
	}
	for i, s := range got.Session {
		if len(s) != 0 {
			t.Errorf("kept %d: %v", i, s)
		}
	}
	if len(got.Alarms) != 1 || got.Alarms[0] > 60 || got.Alarms[0] < 59 {
		t.Errorf("alarms in %v minutes, want one in 60", got.Alarms)
	}
}

func TestPluginKeepsDetailsOutOfLocalStorage(t *testing.T) {
	p := newPlugin(t)
	p.background(testOutis)
	var got struct {
		Local  map[string]any
		Filled bool
	}
	p.eval(`(async () => { `+pluginFormsJS+`
		await browser.send(`+handover("")+`, '`+testOutis+`/forms/spokeo', 7);
		await browser.send({type: 'filled', formId: (await forms(100))[0]});
		const {form} = await browser.send({type: 'state', tabId: 100});
		return {local: browser.storage.local.data, filled: form.filled}; })()`, &got)
	if !maps.Equal(got.Local, map[string]any{"outis": testOutis}) || !got.Filled {
		t.Errorf("%+v", got)
	}
}

// sheetPage is a company's sheet as form-sheet.html writes it; the web tests
// hold that page to the same attributes.
const sheetPage = `<meta name="outis" content="1"><div id="outis-form" hidden data-format="1" data-broker="spokeo" data-company="Spokeo" data-profile="sam" data-person="Sam Example" data-url="https://spokeo.example/optout" data-expected='[{"origin":"https://spokeo.example"}]' data-sent="false"></div>
<div><button type="button" id="outis-fill" hidden>Open and fill</button></div>
<button type="button" class="copy-field" data-value="Sam" data-field="first_name"><span><span class="note">First name</span><span>Sam</span></span></button>
<button type="button" class="copy-field" data-value="Norway" data-field="country" data-code="NO"><span><span class="note">Country</span><span>Norway</span></span></button>
<button type="button" class="copy-field" data-value="11111111-2222-4333-8444-555555555555"><span><span class="note">Advertising ID</span><span>1111</span></span></button>
<form id="outis-sent" method="POST" action="/forms/spokeo/sent"><input type="hidden" name="profile" value="sam"><button>I sent it</button></form>`

// sheet opens page with the plugin's script for Outis in it. What the script
// sends lands in window.sent and gets the answer in window.answer.
func (p *plugin) sheet(page string, connected bool) {
	p.t.Helper()
	p.open(p.url + "/forms/spokeo?html=" + url.QueryEscape(page))
	p.eval(fmt.Sprintf(`window.sent = []; window.answer = {ok: true};
		window.browser = {runtime: {onMessage: {addListener: (f) => { window.listener = f; }}, sendMessage: async (m) => { sent.push(m); return m.type === 'hello' ? {connected: %v} : answer; }}}; 0`, connected), nil)
	p.script("outis-page.js")
	p.script("outis-page.js") // run again when connecting
	p.eval(`new Promise((done) => setTimeout(done, 50))`, nil)
}

func (p *plugin) click(selector string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.b.ctx, p.b.config.Timeout)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.Click(selector)); err != nil {
		p.t.Fatal(err)
	}
}

func TestPluginSheetNeedsARealClick(t *testing.T) {
	p := newPlugin(t)
	const opens = `sent.filter((m) => m.type === 'open')`
	var n int
	p.sheet(sheetPage, true)
	p.eval(`document.getElementById('outis-fill').click(); `+opens+`.length`, &n)
	if n != 0 {
		t.Error("a click made by a script hands over the details")
	}
	p.click("#outis-fill")
	var forms []struct {
		Form struct {
			Format                                       int
			Sheet, Broker, Company, Profile, Person, URL string
			Expected                                     []map[string]any
			Details                                      []map[string]string
		}
	}
	p.eval(opens, &forms)
	if len(forms) != 1 {
		t.Fatalf("one click sent %d", len(forms))
	}
	f := forms[0].Form
	if f.Format != 1 || f.Sheet != p.url+"/forms/spokeo?profile=sam" || f.Broker != "spokeo" || f.Company != "Spokeo" || f.Profile != "sam" || f.Person != "Sam Example" || f.URL != "https://spokeo.example/optout" || len(f.Expected) != 1 {
		t.Errorf("handed over %+v", f)
	}
	if len(f.Details) != 2 || !maps.Equal(f.Details[0], map[string]string{"field": "first_name", "label": "First name", "value": "Sam"}) || f.Details[1]["code"] != "NO" {
		t.Errorf("details %v", f.Details)
	}

	// Which of the two is too old.
	for format, want := range map[string]string{"2": "plugin", "0": "Update Outis"} {
		p.sheet(strings.Replace(sheetPage, `data-format="1"`, `data-format="`+format+`"`, 1), true)
		p.eval(`answer = {ok: false, problem: 'format'}; 0`, nil)
		p.click("#outis-fill")
		var says string
		p.eval(`new Promise((done) => setTimeout(() => done(document.querySelector('[role=status]')?.textContent ?? ''), 50))`, &says)
		if !strings.Contains(says, want) {
			t.Errorf("format %s: says %q", format, says)
		}
	}

	var hidden bool
	p.sheet(sheetPage, false)
	p.eval(`document.getElementById('outis-fill').hidden && sent.every((m) => m.type === 'hello')`, &hidden)
	if !hidden {
		t.Error("the button shows, or the sheet is reported, on an Outis that is not connected")
	}
	p.sheet(strings.Replace(sheetPage, `<meta name="outis" content="1">`, "", 1), true)
	p.eval(`document.getElementById('outis-fill').hidden && sent.length === 0`, &hidden)
	if !hidden {
		t.Error("the script works on a page that is not Outis")
	}
}
