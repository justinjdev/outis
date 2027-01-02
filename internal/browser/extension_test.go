// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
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
		if name, ok := strings.CutPrefix(r.URL.Path, "/extension/"); ok {
			if name == "panel.html" { // Firefox gives the panel its `browser`
				page, _ := os.ReadFile(filepath.Join(extensionDir, name))
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, strings.Replace(string(page), "<head>", "<head><script>globalThis.browser = parent.browser</script>", 1)) //nolint:gosec // our own page
				return
			}
			http.ServeFile(w, r, filepath.Join(extensionDir, filepath.Base(name)))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page, err := os.ReadFile(filepath.Join("../mcpserver/demoforms", filepath.Base(r.URL.Path)+".html"))
		if err != nil {
			page = []byte(r.URL.Query().Get("html"))
		}
		_, _ = fmt.Fprint(w, "<!doctype html><title>Form</title>", strings.ReplaceAll(string(page), "{{other}}", other.URL)) //nolint:gosec // the test asks for the page it wants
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
		"hidden":     {"email": email, "scrolled": "American"},
		"others":     {"email": email, "last_name": "American"},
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
	for _, label := range []string{"Social Security", "Passport", "Code from", "Card number", "Photo"} {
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
	// Hidden fields are not even mentioned; one under something else is.
	p.form("hidden")
	if report, _ = p.fill(); len(report.Left) != 1 || report.reason("Street address") != "covered" || len(report.Offered) != 0 {
		t.Errorf("hidden: %+v", report)
	}
	// The password belongs to the login form beside it.
	p.form("newsletter")
	if report, _ = p.fill(); len(report.Left) != 0 {
		t.Errorf("newsletter: %+v", report)
	}
	// A list that already shows the right country needs nothing.
	p.open(p.url + "/page?html=" + url.QueryEscape(`<form><label>Email<input name=email></label><label>Country<select name=c><option>United States<option>Norway</select></label></form>`))
	if report, _ = p.fill(); !slices.Equal(report.fields(false), []string{"country", "email"}) || len(report.Offered) != 0 {
		t.Errorf("a country that is already right: %+v", report)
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
	p.start(outis)
}

// start is background on the page that is open.
func (p *plugin) start(outis string) {
	p.t.Helper()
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
		await browser.send({type: 'filled', tabId: 100, formId: (await forms(100))[0], report: {filled: [], offered: [], left: []}});
		const {form} = await browser.send({type: 'state', tabId: 100});
		return {local: browser.storage.local.data, filled: form.filled}; })()`, &got)
	if !maps.Equal(got.Local, map[string]any{"outis": testOutis}) || !got.Filled {
		t.Errorf("%+v", got)
	}
}

// sheetPage is a company's sheet as form-sheet.html writes it; the web tests
// hold that page to the same attributes.
const sheetPage = `<meta name="outis" content="1"><div id="outis-form" hidden data-format="1" data-broker="spokeo" data-company="Spokeo" data-profile="sam" data-person="Sam Example" data-url="https://spokeo.example/optout" data-expected='[{"origin":"https://spokeo.example"}]' data-sent="false" data-standing=""></div>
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
	p.sheetScript(connected)
}

func (p *plugin) sheetScript(connected bool) {
	p.t.Helper()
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

func TestPluginHidesItsNoteOnceConnected(t *testing.T) {
	p := newPlugin(t)
	const formsPage = `<meta name="outis" content="1"><div id="plugin-note">An experimental Firefox plugin</div>`
	for _, c := range []struct {
		page            string
		connected, want bool
	}{
		{formsPage, true, true},
		{formsPage, false, false},
		{strings.Replace(formsPage, `<meta name="outis" content="1">`, "", 1), true, false},
	} {
		var hidden bool
		p.sheet(c.page, c.connected)
		p.eval(`document.getElementById('plugin-note').hidden`, &hidden)
		if hidden != c.want {
			t.Errorf("connected %v, %s: hidden %v", c.connected, c.page, hidden)
		}
	}
}

// panel opens the named form from a sheet, for the plugin connected to an Outis
// on this computer. change edits the handover.
func (p *plugin) panel(form, change string) {
	p.t.Helper()
	p.form(form)
	p.start("http://localhost:8080")
	p.eval(`(async () => {
		const {form} = `+handover("form.sheet = 'http://localhost:8080/forms/spokeo?profile=sam'; form.url = location.href; form.expected = [{origin: location.origin}]; "+change)+`;
		browser.open.push({id: 7, url: form.sheet});
		const answer = await browser.send({type: 'open', form}, form.sheet, 7);
		browser.active = 100;
		if (!answer.ok) throw new Error(answer.problem);
	})()`, nil)
}

// press presses the toolbar button and then the panel's buttons, and returns
// what the panel says in the end.
func (p *plugin) press(buttons ...string) (says string) {
	p.t.Helper()
	p.eval(`browser.press()`, nil)
	return p.then(buttons...)
}

func (p *plugin) then(buttons ...string) (says string) {
	p.t.Helper()
	for _, b := range buttons {
		p.eval(`browser.settle(`+quote(b)+`)`, nil)
	}
	p.eval(`browser.says()`, &says)
	return says
}

func contains(t *testing.T, says string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(says, w) {
			t.Errorf("the panel does not say %q:\n%s", w, says)
		}
	}
}

func TestPanelConnects(t *testing.T) {
	p := newPlugin(t)
	p.open(p.url + "/page?html=" + url.QueryEscape(`<meta name="outis" content="1">`))
	p.start("")
	contains(t, p.press(), "Connect to the Outis at "+p.url+"?")
	contains(t, p.then("Connect"), "Connected.", "press Open with the plugin", "Turn on")
	contains(t, p.press(), "Connected.")
	var outis string
	p.eval(`browser.storage.local.data.outis`, &outis)
	if outis != p.url {
		t.Errorf("connected to %q", outis)
	}
	p.form("required")
	p.start("http://localhost:8080")
	contains(t, p.press(), "This tab is not a form you opened from Outis.", "Open a company on the Forms page")
	if len(p.values()) != 0 {
		t.Error("fills in a page nobody opened from Outis")
	}
}

func TestPanelFillsOnTheFirstPressOnly(t *testing.T) {
	p := newPlugin(t)
	const clear = `document.querySelectorAll('input').forEach((e) => { e.value = ''; })`
	p.panel("required", "")
	says := p.press()
	contains(t, says, "Spokeo", "For: Sam", "Filled in", "Email", "City", "You do", "Request type", "It also has room for", "Phone", "Check it, then press the site's own send button.")
	if len(p.values()) != 4 {
		t.Errorf("first press: %v", p.values())
	}
	p.eval(clear, nil)
	if again := p.press(); len(p.values()) != 0 || again != says {
		t.Errorf("second press filled in %v and says\n%s", p.values(), again)
	}
	if p.then("Fill this page"); len(p.values()) != 4 {
		t.Errorf("Fill this page: %v", p.values())
	}
	if p.then("Fill in Phone"); p.values()["phone"] == "" || p.values()["address"] != "" {
		t.Errorf("Fill in Phone: %v", p.values())
	}

	// A page that only leads to the form does not use up the first press.
	p.panel("required", "")
	p.eval(`window.kept = document.querySelector('form'); kept.replaceWith('Our privacy policy'); 0`, nil)
	contains(t, p.press(), "No fields found here.")
	p.eval(`document.body.append(kept)`, nil)
	if p.press(); len(p.values()) != 4 {
		t.Errorf("the form after a page without one: %v", p.values())
	}

	p.panel("frame", "")
	contains(t, p.press(), "frame that Firefox keeps closed")
	p.panel("required", "")
	p.eval(`browser.closed = true; 0`, nil)
	contains(t, p.press(), "Firefox does not let plugins")
}

func TestPanelLeavesAnInPlaceThankYouAlone(t *testing.T) {
	p := newPlugin(t)
	p.panel("in-place", "")
	p.press()
	if p.values()["email"] == "" {
		t.Fatal("the form was not filled in")
	}
	p.eval(`document.querySelector('form').requestSubmit()`, nil)
	contains(t, p.press(), "I sent it")
	if got := p.values(); len(got) != 0 {
		t.Errorf("filled in on the thank-you page: %v", got)
	}
}

func TestPanelAsksOnAnotherAddress(t *testing.T) {
	p := newPlugin(t)
	p.panel("required", `form.expected = [{origin: 'https://spokeo.example'}, {origin: 'https://www.spokeo.example'}]`)
	for range 2 { // the yes is for one page only, so the next one asks again
		contains(t, p.press(), "This page is on 127.0.0.1:", "Outis expected spokeo.example.")
		if got := p.values(); len(got) != 0 {
			t.Errorf("filled in before the yes: %v", got)
		}
		if p.then("Fill in here anyway"); len(p.values()) != 4 {
			t.Errorf("after the yes: %v", p.values())
		}
		p.eval(`document.querySelectorAll('input').forEach((e) => { e.value = ''; })`, nil)
	}

	p.panel("required", "")
	p.eval(`browser.activeURL = 'http://spokeo.example/optout'; 0`, nil)
	contains(t, p.press(), "This page is not encrypted")
	if got := p.values(); len(got) != 0 {
		t.Errorf("filled in without encryption: %v", got)
	}

	// The page changed between the look at its address and the filling in.
	p.panel("required", "form.expected = [{origin: 'https://spokeo.example'}]")
	p.eval(`browser.activeURL = 'https://spokeo.example/optout'; 0`, nil)
	p.press()
	if got := p.values(); len(got) != 0 {
		t.Errorf("filled in on a page other than the one it checked: %v", got)
	}
}

func TestPanelRecordsOnlyWhatOutisShows(t *testing.T) {
	p := newPlugin(t)
	for _, c := range []struct{ name, answer, sheet, want string }{
		{"recorded", "{submitting: true}", "{type: 'sheet', broker: 'spokeo', profile: 'sam', sent: true}", "Recorded in Outis."},
		{"sent before", "{settled: true, standing: 'You sent its form'}", "", "Nothing new was recorded.\n\nYou sent its form."},
		{"link opened before", "{settled: true, standing: 'You confirmed your request'}", "", "Nothing new was recorded.\n\nYou confirmed your request."},
		{"link opened meanwhile", "{submitting: true}", "{type: 'sheet', broker: 'spokeo', profile: 'sam', sent: false, already: true, standing: 'You confirmed your request'}", "Nothing new was recorded.\n\nYou confirmed your request."},
		{"sent meanwhile", "{submitting: true}", "{type: 'sheet', broker: 'spokeo', profile: 'sam', sent: true, already: true, standing: 'You sent its form'}", "Nothing new was recorded."},
		{"settled, without a word about it", "{submitting: true}", "{type: 'sheet', broker: 'spokeo', profile: 'sam', sent: false, standing: 'It confirmed'}", "Nothing new was recorded.\n\nIt confirmed."},
		{"Outis says no", "{submitting: true}", "{type: 'sheet', broker: 'spokeo', profile: 'sam', sent: false}", "Not recorded."},
		{"another person's sheet", "{submitting: true}", "{type: 'sheet', broker: 'spokeo', profile: 'pat', sent: true}", "Not recorded."},
		{"login page", "{submitting: true}", "", "Not recorded."},
	} {
		p.panel("required", "")
		p.press()
		p.eval(`browser.asked = []; browser.onTabMessage = (id, msg) => {
				browser.asked.push([id, msg]);
				const loaded = () => browser.tabs.onUpdated.fire(7, {status: 'complete'}, {id: 7});
				const update = browser.tabs.update;
				browser.tabs.update = async (id, change) => { // the sheet loads again
					browser.loaded = change.url;
					const sheet = `+orNull(c.sheet)+`;
					if (sheet) setTimeout(() => browser.send(sheet, 'http://localhost:8080/forms/spokeo?profile=sam', 7), 10);
					setTimeout(loaded, 20);
					browser.tabs.update = update;
				};
				setTimeout(loaded, 10);
				return `+c.answer+`;
			}; 0`, nil)
		p.then("I sent it")
		p.eval(`(async () => { for (let i = 0; i < 40 && browser.says().includes('Recording'); i++) await new Promise((done) => setTimeout(done, 100)); })()`, nil)
		contains(t, p.then(), c.want)
		var got struct {
			Kept   bool
			Asked  [][]any
			Loaded string
		}
		p.eval(`({kept: Object.keys(browser.storage.session.data).some((k) => k.startsWith('form:')), asked: browser.asked, loaded: browser.loaded ?? ''})`, &got)
		if got.Kept != (c.want == "Not recorded.") {
			t.Errorf("%s: details kept: %v", c.name, got.Kept)
		}
		if len(got.Asked) != 1 || fmt.Sprint(got.Asked[0]) != "[7 map[broker:spokeo profile:sam type:record]]" {
			t.Errorf("%s: asked the sheet %v", c.name, got.Asked)
		}
		if c.answer == "{submitting: true}" && got.Loaded != "http://localhost:8080/forms/spokeo?profile=sam" {
			t.Errorf("%s: loaded %q", c.name, got.Loaded)
		}
	}
}

func orNull(js string) string {
	if js == "" {
		return "null"
	}
	return js
}

func TestPanelReopensAClosedSheet(t *testing.T) {
	p := newPlugin(t)
	for sent, want := range map[string]string{"false": "Press I sent it on the Outis page that just opened.", "true, standing: 'You sent its form'": "Nothing new was recorded.", "false, standing: 'It confirmed'": "It confirmed."} {
		p.panel("required", "")
		p.press()
		p.eval(`browser.open = browser.open.filter((t) => t.id !== 7);
			browser.onTabMessage = (id) => { if (id === 7) throw new Error('no such tab'); };
			const create = browser.tabs.create;
			browser.tabs.create = async (tab) => {
				const t = await create(tab);
				setTimeout(() => browser.send({type: 'sheet', broker: 'spokeo', profile: 'sam', sent: `+sent+`}, t.url, t.id), 10);
				return t;
			}; 0`, nil)
		contains(t, p.then("I sent it"), want)
		// The tab the sheet was in may show something else by now. It stays as it is.
		var changed bool
		p.eval(`(async () => { const update = browser.tabs.update; let changed = false;
			browser.tabs.update = async (...args) => { changed = true; return update(...args); };
			await browser.tabs.onUpdated.fire(7, {status: 'complete'}, {id: 7});
			browser.tabs.update = update;
			return changed; })()`, &changed)
		if changed {
			t.Error("the tab that had the sheet was sent elsewhere")
		}
		var tabs []struct {
			URL    string
			Active bool
		}
		p.eval(`browser.open.filter((t) => t.id !== 100)`, &tabs)
		if sent != "false" && len(tabs) != 0 {
			t.Errorf("it was recorded already, and left open %v", tabs)
		}
		if sent == "false" && (len(tabs) != 1 || tabs[0].URL != "http://localhost:8080/forms/spokeo?profile=sam" || !tabs[0].Active) {
			t.Errorf("opened %v", tabs)
		}
	}
}

// A reopened sheet that Outis no longer has for this person has no button to press.
func TestPanelSaysWhenTheSheetIsGone(t *testing.T) {
	p := newPlugin(t)
	for login, want := range map[bool]string{false: "Not recorded.", true: "Press I sent it on the Outis page that just opened."} {
		p.panel("required", "")
		p.press()
		p.eval(`window.setTimeout = ((real) => (f, ms) => real(f, ms / 20))(window.setTimeout.bind(window));
			browser.open = browser.open.filter((t) => t.id !== 7);
			browser.onTabMessage = () => { throw new Error('no such tab'); };
			const create = browser.tabs.create;
			browser.tabs.create = async (tab) => {
				const t = await create(tab);
				if (`+fmt.Sprint(login)+`) t.url = 'http://localhost:8080/login';
				setTimeout(() => browser.tabs.onUpdated.fire(t.id, {status: 'complete'}), 10);
				return t;
			}; 0`, nil)
		p.then("I sent it")
		p.eval(`(async () => { for (let i = 0; i < 400 && browser.says().includes('Recording'); i++) await new Promise((done) => setTimeout(done, 200)); })()`, nil)
		contains(t, p.then(), want)
		var kept bool
		p.eval(`Object.keys(browser.storage.session.data).some((k) => k.startsWith('form:'))`, &kept)
		if !kept {
			t.Errorf("login %v: the details are gone", login)
		}
	}
}

func TestPanelShowsPageTextAsText(t *testing.T) {
	p := newPlugin(t)
	p.panel("unmarked", "form.company = '<b>Spokeo</b>'")
	p.eval(`document.querySelector('form').insertAdjacentHTML('beforeend', '<label>Phone &lt;img src=x onerror=parent.hacked=1&gt;<input name=x></label><label>Request &lt;img src=x&gt;<select required name=y><option>a<option>b</select></label>')`, nil)
	contains(t, p.press(), "<img src=x onerror=parent.hacked=1>", "<img src=x>", "<b>Spokeo</b>")
	var added int
	p.eval(`browser.panel.contentDocument.querySelectorAll('main img, main b').length + (window.hacked ?? 0)`, &added)
	if added != 0 {
		t.Error("text from a page became part of the panel")
	}
}

// The sheet records with its own button, for its own company and person only.
func TestPluginSheetRecords(t *testing.T) {
	p := newPlugin(t)
	const submits = `window.posted = []; document.addEventListener('submit', (e) => { e.preventDefault(); posted.push(e.target.id + ' ' + new FormData(e.target).get('profile')); }); 0`
	for msg, want := range map[string]string{
		`{type: 'record', broker: 'spokeo', profile: 'sam'}`: `{"submitting":true} ["outis-sent sam"]`,
		`{type: 'record', broker: 'spokeo', profile: 'pat'}`: `null []`,
		`{type: 'record', broker: 'other', profile: 'sam'}`:  `null []`,
		`{type: 'else', broker: 'spokeo', profile: 'sam'}`:   `null []`,
	} {
		p.sheet(sheetPage, true)
		p.eval(submits, nil)
		var got string
		p.eval(`(async () => { const a = await listener(`+msg+`); await new Promise((done) => setTimeout(done, 50)); return JSON.stringify(a ?? null) + ' ' + JSON.stringify(posted); })()`, &got)
		if got != want {
			t.Errorf("%s: %s, want %s", msg, got, want)
		}
	}
	page, _, _ := strings.Cut(strings.Replace(sheetPage, `data-standing=""`, `data-standing="You confirmed your request"`, 1), `<form`)
	p.sheet(page, true)
	var got map[string]any
	p.eval(`listener({type: 'record', broker: 'spokeo', profile: 'sam'})`, &got)
	if got["settled"] != true || got["standing"] != "You confirmed your request" {
		t.Errorf("a sheet that is done: %v", got)
	}
	// Outis answers with the sheet itself when there was nothing to record.
	p.open(p.url + "/forms/spokeo?already=1&html=" + url.QueryEscape(page))
	p.sheetScript(true)
	p.eval(`sent.find((m) => m.type === 'sheet')`, &got)
	if got["already"] != true || got["sent"] != false || got["standing"] != "You confirmed your request" {
		t.Errorf("reports %v", got)
	}
}

func TestPluginPackage(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the plugin is packed on a Mac or Linux")
	}
	if _, err := exec.LookPath("zip"); err != nil {
		t.Skip("no zip here")
	}
	dir := t.TempDir()
	out, err := exec.Command("../../scripts/extension.sh", dir).CombinedOutput() //nolint:gosec // our own script
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	packed := strings.TrimSpace(string(out))
	z, err := zip.OpenReader(packed)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(data)
	}
	want := []string{"background.js", "fields.js", "icon.svg", "manifest.json", "outis-page.js", "panel.css", "panel.html", "panel.js", "places.js"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Errorf("packed %v\nwant %v", got, want)
	}

	// More access, a connection or code from elsewhere is a decision, not a detail.
	var m struct {
		Version             string
		Permissions         []string
		OptionalPermissions []string `json:"optional_permissions"`
		HostPermissions     []string `json:"host_permissions"`
		OptionalHosts       []string `json:"optional_host_permissions"`
		ContentScripts      []any    `json:"content_scripts"`
		Settings            struct {
			Gecko struct {
				UpdateURL string `json:"update_url"`
			}
		} `json:"browser_specific_settings"`
	}
	if err := json.Unmarshal([]byte(files["manifest.json"]), &m); err != nil {
		t.Fatal(err)
	}
	if want := "outis-forms-" + m.Version + ".zip"; filepath.Base(packed) != want {
		t.Errorf("packed as %s, want %s", filepath.Base(packed), want)
	}
	// An installed plugin looks for updates here for good, so it has to be the branch that gets them.
	if want := "https://raw.githubusercontent.com/justinjdev/outis/main/extension/updates.json"; m.Settings.Gecko.UpdateURL != want {
		t.Errorf("updates come from %q, want %q", m.Settings.Gecko.UpdateURL, want)
	}
	if !slices.Equal(m.Permissions, []string{"activeTab", "scripting", "storage", "alarms"}) || !slices.Equal(m.OptionalHosts, []string{"http://*/*", "https://*/*"}) || len(m.OptionalPermissions)+len(m.HostPermissions)+len(m.ContentScripts) > 0 {
		t.Errorf("the plugin asks for %+v", m)
	}
	for name, text := range files {
		if !strings.HasSuffix(name, ".js") && !strings.HasSuffix(name, ".html") {
			continue
		}
		if name == "places.js" { // what to ask Firefox for, not an address to open
			text = strings.Replace(text, `['https://*/*', 'http://localhost/*', 'http://127.0.0.1/*']`, "", 1)
		}
		for _, bad := range []string{"fetch(", "XMLHttpRequest", "WebSocket", "sendBeacon", "innerHTML", "eval(", "http://", "https://"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains %s", name, bad)
			}
		}
	}
}

// Firefox gives scripts "" for autocomplete values it doesn't fill in itself,
// such as one-time-code and bday, so the plugin has to read the attribute.
func TestPluginReadsAutocompleteAsFirefoxShowsIt(t *testing.T) {
	p := newPlugin(t)
	p.open(p.url + "/page?html=" + url.QueryEscape(`<form><label>Email<input name=email required></label><label>Your name<input name=code autocomplete="One-Time-Code" required></label>
		<label>Your name<input name=code2 autocomplete="section-a one-time-code" required></label><input name=born type=date autocomplete=bday required></form>`))
	p.eval(`Object.defineProperty(HTMLInputElement.prototype, 'autocomplete', {get: () => ''}); 0`, nil)
	report, _ := p.fill()
	if got := p.values(); !maps.Equal(got, map[string]string{"email": "sample@example.invalid"}) || report.reason("Your name") != "yours" || !slices.Equal(report.fields(true), []string{"date_of_birth"}) {
		t.Errorf("filled in %v, report %+v", got, report)
	}
}

// The page that is open holds html, as a form or as several.
func (p *plugin) show(html string) {
	p.t.Helper()
	p.open(p.url + "/page?html=" + url.QueryEscape(html))
}

func TestPluginPicksTheOptOutForm(t *testing.T) {
	p := newPlugin(t)
	const contact = `<h2>Contact us</h2><form><label>Name <input name=c1 required></label><label>Email <input name=c2 type=email required></label><label>Phone <input name=c3 required></label><label>Message <textarea name=c4 required></textarea></label><button>Send</button></form>`
	const news = `<form><h3>Stay informed</h3><p>You can unsubscribe or opt out at any time.</p><label>First name <input name=n1 required></label><label>Last name <input name=n2 required></label><label>Email <input name=n3 required></label><button>Subscribe</button></form>`
	const email = "sample@example.invalid"
	for name, c := range map[string]struct {
		html string
		want map[string]string
	}{
		"bigger contact form": {contact + `<h2>Opt out</h2><form><label>Email <input name=o required></label><label>Link to your listing <input name=l></label><button>Submit</button></form>`, map[string]string{"o": email}},
		"bigger newsletter":   {`<h2>Remove my data</h2><form><label>Email <input name=o required></label><label>Profile URL <input name=l></label><button>Submit</button></form>` + news, map[string]string{"o": email}},
		"only a newsletter":   {`<h2>Privacy policy</h2><p>To opt out, use our form.</p>` + news, map[string]string{}},
		"no form elements":    {`<h1>Opt out</h1><div><label>Email <input name=o required></label><label>City <input name=city required></label><button>Submit</button></div><footer><p>Newsletter</p><label>Email <input name=n required></label><button>Subscribe</button></footer>`, map[string]string{"o": email, "city": "Austin"}},
		"do not sell":         {`<h2>Do Not Sell My Info</h2><form><p>We will search our records.</p><label>Email <input name=o required></label><button>Submit</button></form>`, map[string]string{"o": email}},
		"only a contact form": {contact, map[string]string{"c1": "Sample American", "c2": email, "c3": "+1 512 555 0100"}},
		"a second name":       {`<form><label>First name <input name=a required></label><label>Email <input name=b required></label><label>Confirm email <input name=c required></label><p>Agent</p><label>First name <input name=d required></label><label>Email <input name=e required></label><button>Opt out</button></form>`, map[string]string{"a": "Sample", "b": email, "c": email}},
	} {
		p.show(c.html)
		p.fill()
		if got := p.values(); !maps.Equal(got, c.want) {
			t.Errorf("%s: filled in %v, want %v", name, got, c.want)
		}
	}
}

func TestPluginTrustsTheLabelOverHiddenHints(t *testing.T) {
	p := newPlugin(t)
	p.show(`<form><label>Email <input name=email required></label><label>Promo code <input name=promo autocomplete=street-address required></label>
		<label>Favourite colour <input name=colour type=tel required></label><input name=x type=tel placeholder="Code" required>
		<input name=mail type=email placeholder="you@example.com" required><button>Opt out</button></form>`)
	report, _ := p.fill()
	if got := p.values(); !maps.Equal(got, map[string]string{"email": "sample@example.invalid"}) && !maps.Equal(got, map[string]string{"email": "sample@example.invalid", "mail": "sample@example.invalid"}) {
		t.Errorf("filled in %v", got)
	}
	for _, label := range []string{"Promo code", "Favourite colour", "Code"} {
		if report.reason(label) != "unclear" {
			t.Errorf("%s: %+v", label, report.Left)
		}
	}
	p.show(`<form><input name=mail type=email placeholder="you@example.com" required><button>Opt out</button></form>`)
	if p.fill(); p.values()["mail"] == "" {
		t.Error("an example as placeholder makes an email field unclear")
	}
}

func TestPluginKeepsWhatThePersonChose(t *testing.T) {
	p := newPlugin(t)
	p.show(`<form><label>Email <input name=email required></label><label>State <select name=s required><option>Alaska<option>Texas<option>Ohio<option selected>Utah</select></label>
		<label>Phone <input name=phone required value="(___) ___-____"></label><label>Mobile <input name=short required maxlength=12></label><button>Opt out</button></form>`)
	p.eval(`document.querySelector('select').selectedIndex = 2; 0`, nil)
	report, _ := p.fill()
	got := p.values()
	if got["s"] != "Ohio" || report.reason("State") != "has-value" {
		t.Errorf("the chosen state became %q: %+v", got["s"], report)
	}
	if got["phone"] != "+1 512 555 0100" || got["short"] != "5125550100" {
		t.Errorf("phones %q and %q", got["phone"], got["short"])
	}
	p.eval(`document.querySelector('[name=phone]').value = '+'; document.querySelector('[name=phone]').addEventListener('input', (e) => { e.target.value = '+'; }); 0`, nil)
	if report, _ = p.fill(); report.reason("Phone") != "did-not-stick" {
		t.Errorf("an empty phone field counts as filled in: %+v", report)
	}
}

// A tab can go from one form back to Outis and on to the next company.
func TestPluginOpensTheNextFormFromAFormsTab(t *testing.T) {
	p := newPlugin(t)
	p.background(testOutis)
	var got struct {
		Company, Person string
		Kept            int
	}
	p.eval(`(async () => {
		await browser.send(`+handover("")+`, '`+testOutis+`/forms/spokeo', 7);
		await browser.send(`+handover("form.company = 'Bravo'; form.person = 'Pat'")+`, '`+testOutis+`/forms/bravo', 100);
		await new Promise((done) => setTimeout(done, 50));
		const {form} = await browser.send({type: 'state', tabId: 101});
		return {company: form.company, person: form.person, kept: Object.keys(browser.storage.session.data).filter((k) => k.startsWith('form:')).length}; })()`, &got)
	if got.Company != "Bravo" || got.Person != "Pat" || got.Kept != 1 {
		t.Errorf("the new tab belongs to %+v, want Bravo for Pat and the old form forgotten", got)
	}
}

// alone opens the named form from a sheet while the plugin may fill in by
// itself, and runs js before the page has loaded. Time runs 20 times faster.
func (p *plugin) alone(form, change, js string) {
	p.t.Helper()
	p.panel(form, change)
	p.eval(`window.setTimeout = ((real) => (f, ms) => real(f, ms / 20))(window.setTimeout.bind(window));
		browser.allowed.push('https://*/*', 'http://127.0.0.1/*'); browser.real = true; browser.ran = [];
		window.did = []; document.addEventListener('submit', (e) => { e.preventDefault(); did.push('sent'); }); `+js+`; 0`, nil)
}

// loads is the tab having loaded a page. It returns the mark on the button.
func (p *plugin) loads(tab int) (badge string) {
	p.t.Helper()
	p.eval(fmt.Sprintf(`browser.tabs.onUpdated.fire(%d, {status: 'complete'}).then(() => browser.badges[%d]?.text ?? '')`, tab, tab), &badge)
	return badge
}

func TestPluginFillsInAlone(t *testing.T) {
	p := newPlugin(t)
	const site = `browser.open.find((t) => t.id === 100).url = `
	for _, c := range []struct {
		name, form, change, js string
		tab                    int
		fills                  bool
		badge                  string
		reads                  bool
	}{
		{"on", "required", "", "", 100, true, "4", true},
		{"off", "required", "", "browser.allowed = ['http://localhost/*']", 100, false, "!", false},
		{"taken back in Firefox's settings", "required", "", "browser.permissions.remove({origins: ['https://*/*', 'http://127.0.0.1/*']})", 100, false, "!", false},
		{"only the all-sites part left", "required", "", "browser.permissions.remove({origins: ['http://127.0.0.1/*']})", 100, false, "!", false},
		{"another site", "required", "form.expected = [{origin: 'https://spokeo.example'}]", "", 100, false, "!", false},
		{"another form on the same site", "required", "form.expected = [{origin: location.origin, path: '/other'}]", "", 100, false, "!", false},
		{"not encrypted", "required", "", site + "'http://spokeo.example/optout'", 100, false, "!", false},
		{"moved on since its address was read", "required", "form.expected = [{origin: 'https://spokeo.example'}]", site + "'https://spokeo.example/optout'", 100, false, "!", true},
		{"a tab the form opened", "required", "", "browser.open.push({id: 20, url: location.href}); browser.tabs.onCreated.fire({id: 20, openerTabId: 100})", 20, false, "!", false},
		{"someone's own tab", "required", "", "browser.open.push({id: 55, url: location.href})", 55, false, "", false},
		{"opened long ago", "required", "", "for (const [k, v] of Object.entries(browser.storage.session.data)) if (k.startsWith('form:')) v.opened -= 61000", 100, false, "!", false},
		{"late", "required", "", "{ const f = document.querySelector('form'); f.remove(); setTimeout(() => document.body.append(f), 3500); }", 100, true, "4", true},
		{"too late", "required", "", "{ const f = document.querySelector('form'); f.remove(); setTimeout(() => document.body.append(f), 30000); }", 100, false, "!", true},
		{"closed to plugins", "frame", "", "", 100, false, "!", true},
	} {
		p.alone(c.form, c.change, c.js)
		badge := p.loads(c.tab)
		if got := len(p.values()) > 0; got != c.fills || badge != c.badge {
			t.Errorf("%s: filled in %v, mark %q", c.name, p.values(), badge)
		}
		var got struct {
			Ran     int
			Did     []string
			Checked int
		}
		p.eval(`({ran: browser.ran.length, did, checked: document.querySelectorAll('input:checked').length})`, &got)
		if got.Ran > 0 != c.reads {
			t.Errorf("%s: ran %d scripts in the page", c.name, got.Ran)
		}
		if len(got.Did) > 0 || got.Checked > 0 {
			t.Errorf("%s: did %v, ticked %d", c.name, got.Did, got.Checked)
		}
	}

	// The panel has the report, and "I sent it".
	p.alone("required", "", "")
	p.loads(100)
	p.eval(`document.querySelectorAll('input').forEach((e) => { e.value = ''; })`, nil)
	contains(t, p.press(), "Filled in", "Email", "You do", "Request type", "I sent it")
	if len(p.values()) != 0 {
		t.Errorf("the press filled in again: %v", p.values())
	}
}

func TestPluginFillsInAloneOnlyOnce(t *testing.T) {
	p := newPlugin(t)
	p.alone("in-place", "", "")
	if p.loads(100); p.values()["email"] == "" {
		t.Fatal("the form was not filled in")
	}
	p.eval(`document.querySelector('form').requestSubmit()`, nil)
	if badge := p.loads(100); badge != "!" || len(p.values()) != 0 {
		t.Errorf("on the thank-you page: %v, mark %q", p.values(), badge)
	}

	// Filled in by a press, before Firefox was asked for access.
	p.alone("in-place", "", "browser.real = false")
	p.press()
	p.eval(`document.querySelector('form').requestSubmit(); browser.panel.remove(); browser.panel = null; browser.real = true; 0`, nil)
	if badge := p.loads(100); badge != "!" || len(p.values()) != 0 {
		t.Errorf("after a press on the page before: %v, mark %q", p.values(), badge)
	}

	// A first page only the person can fill in. What follows may thank for it.
	p.alone("required", "", `window.kept = document.querySelector('form'); kept.replaceWith(Object.assign(document.createElement('form'), {innerHTML: '<label>Link to your listing <input name=link required></label><button>Opt out</button>'}))`)
	p.loads(100)
	p.eval(`document.querySelector('form').replaceWith(kept)`, nil)
	if badge := p.loads(100); badge != "!" || len(p.values()) != 0 {
		t.Errorf("after a page with other fields: %v, mark %q", p.values(), badge)
	}

	// A redirect is no form yet, and two loads at once fill in once.
	p.alone("required", "", `browser.open.find((t) => t.id === 100).url = 'https://elsewhere.example/'`)
	if badge := p.loads(100); badge != "!" {
		t.Errorf("before the redirect: mark %q", badge)
	}
	p.eval(`browser.open.find((t) => t.id === 100).url = location.href; window.writes = 0; document.addEventListener('input', () => { writes += 1; }); browser.tabs.onUpdated.fire(100, {status: 'complete'}); 0`, nil)
	badge := p.loads(100)
	var writes int
	p.eval(`writes`, &writes)
	if badge != "4" || len(p.values()) != 4 || writes != 4 {
		t.Errorf("after the redirect: %v in %d writes, mark %q", p.values(), writes, badge)
	}

	// The mark goes with the form.
	p.eval(`(async () => { for (const name of Object.keys(browser.alarmsSet)) await browser.alarms.onAlarm.fire({name}); return browser.badges[100].text ?? ''; })()`, &badge)
	if badge != "" {
		t.Errorf("mark %q on a form that is forgotten", badge)
	}
}

func TestPanelMarksAFilledForm(t *testing.T) {
	p := newPlugin(t)
	p.panel("required", "")
	if badge := p.loads(100); badge != "!" {
		t.Errorf("before the press: %q", badge)
	}
	p.press()
	var badge string
	p.eval(`browser.badges[100].text`, &badge)
	if badge != "4" {
		t.Errorf("after the press: %q", badge)
	}
}

func TestPanelTurnsFillingInAloneOnAndOff(t *testing.T) {
	p := newPlugin(t)
	p.open(p.url + "/page?html=" + url.QueryEscape(`<meta name="outis" content="1">`))
	p.start("")
	p.press("Connect")
	allowed := func(want ...string) {
		t.Helper()
		var got []string
		p.eval(`browser.allowed`, &got)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("Firefox allows %q, want %q", got, want)
		}
	}
	const off, on = "press Open with the plugin", "press Open and fill"
	contains(t, p.then(), off, "Firefox will ask you to allow access to all websites", "reads no other page")
	allowed("http://127.0.0.1/*")

	p.eval(`browser.refuse = true; 0`, nil)
	contains(t, p.then("Turn on"), "Not turned on.", off)
	allowed("http://127.0.0.1/*")
	p.eval(`browser.refuse = false; browser.told = []; browser.onTabMessage = (id, msg) => { browser.told.push([id, msg.type, msg.alone]); }; browser.open = [{id: 1, url: location.href}, {id: 2, url: 'http://127.0.0.1:1/'}]; 0`, nil)
	contains(t, p.then("Turn on"), "Turned on.", on, "access to all websites")
	allowed("http://127.0.0.1/*", "http://localhost/*", "https://*/*")
	contains(t, p.press(), "Connected.", on)
	contains(t, p.then("Turn off"), "Turned off.", off)
	allowed("http://127.0.0.1/*")
	contains(t, p.press(), "Connected.", off)
	var told string
	p.eval(`JSON.stringify(browser.told)`, &told)
	if told != `[[1,"alone",true],[1,"alone",false]]` {
		t.Errorf("open Outis pages were told %s", told)
	}

	// Firefox notes no address for an Outis connected while all are allowed.
	p.eval(`browser.allowed = ['https://*/*', 'http://localhost/*']; browser.storage.local.data.outis = 'https://outis.home'; document.querySelector('meta[name=outis]').remove(); 0`, nil)
	contains(t, p.press("Turn off"), "Connect to the Outis at https://outis.home?")
	p.then("Connect")
	allowed("https://outis.home/*")
}

func TestPluginSheetSaysWhatItsButtonDoes(t *testing.T) {
	p := newPlugin(t)
	check := func(button string, hint bool) {
		t.Helper()
		var got struct {
			Button string
			Hint   bool
		}
		p.eval(`(() => { const s = document.querySelector('[role=status]'); return {button: document.getElementById('outis-fill').textContent, hint: Boolean(s && !s.hidden && s.textContent.includes('The form opens empty'))}; })()`, &got)
		if got.Button != button || got.Hint != hint {
			t.Errorf("%+v, want %q and %v", got, button, hint)
		}
	}
	p.sheet(sheetPage, true)
	check("Open with the plugin", true)
	p.eval(`listener({type: 'alone', alone: true}).then(() => 0)`, nil)
	check("Open and fill", false)
	p.click("#outis-fill")
	check("Open and fill", false)
	p.eval(`listener({type: 'alone', alone: false}).then(() => 0)`, nil)
	check("Open with the plugin", true)
}

func TestPanelNamesTheDetailItGave(t *testing.T) {
	p := newPlugin(t)
	p.panel("required", "")
	p.eval(`document.querySelector('[name=city]').closest('label').firstChild.textContent = 'Town you live in, for our records '; 0`, nil)
	contains(t, p.press(), "City\nTown you live in, for our records")
}
