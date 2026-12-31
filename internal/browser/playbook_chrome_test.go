// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/playbook"
)

// ticketForm copies the parts of the live Whitepages request form (read on
// 2026-12-31) that the 411.com playbook touches or that get sent along.
const ticketForm = `<html><body>
<form id="new_request" action="/hc/en-us/requests" method="post">
<input type="hidden" name="authenticity_token" value="tok">
<select name="request[ticket_form_id]" id="request_issue_type_select"><option value="360002296993" selected>Delete</option></select>
<input type="text" name="request[anonymous_requester_email]" id="request_anonymous_requester_email">
<input type="hidden" name="request[custom_fields][16751491592475]" id="request_custom_fields_16751491592475" value="">
<input type="text" name="request[subject]" id="request_subject" maxlength="150">
<textarea name="request[description]" id="request_description"></textarea>
<input type="submit" name="commit" value="Submit">
</form></body></html>`

const consumerRights = "/privacy/consumer-rights"

// ticketSite serves page and answers a post the way answer says.
type ticketSite struct {
	*httptest.Server
	mu    sync.Mutex
	posts []url.Values
	agent string
}

func newTicketSite(t *testing.T, page string, answer http.HandlerFunc) *ticketSite {
	t.Helper()
	s := &ticketSite{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		s.mu.Lock()
		s.agent = r.UserAgent()
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			s.posts = append(s.posts, r.PostForm)
		}
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodPost:
			answer(w, r)
		case r.URL.Path == consumerRights:
			_, _ = w.Write([]byte("<html><body>Consumer rights</body></html>"))
		default:
			_, _ = w.Write([]byte(page))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *ticketSite) received() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts
}

func accept(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, consumerRights, http.StatusFound)
}

func formAgain(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte("<html><body>Description cannot be blank" + ticketForm + "</body></html>"))
}

// whitepages is the shipped 411.com playbook pointed at a local site.
func whitepages(t *testing.T, site string) playbook.Playbook {
	t.Helper()
	all, err := playbook.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.URL != "411.com" {
			continue
		}
		for _, s := range p.Steps {
			for i := range s.Actions {
				if s.Type == "optOut" && s.Actions[i].Type == "navigate" {
					s.Actions[i].URL = site + "/hc/en-us/requests/new"
				}
			}
		}
		return p
	}
	t.Fatal("no 411.com playbook")
	return playbook.Playbook{}
}

func texan() *config.Profile {
	return &config.Profile{FirstName: "Jane", LastName: "Sample", Email: "jane@example.com", City: "Austin", State: "TX", Phone: "555-0100", Address: "1 Secret St"}
}

func playbookBrowser(t *testing.T, p *config.Profile) *Browser {
	t.Helper()
	orig := confirmWait
	confirmWait = 1500 * time.Millisecond
	t.Cleanup(func() { confirmWait = orig })
	cfg := chromeConfig(t)
	cfg.UserAgent = ""
	b, err := New(cfg, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	startOrSkip(t, b)
	return b
}

func TestPlaybookSubmitsExactlyTheExpectedFields(t *testing.T) {
	site := newTicketSite(t, ticketForm, accept)
	res, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != PlaybookSubmitted {
		t.Fatalf("result = %+v", res)
	}
	posts := site.received()
	if len(posts) != 1 {
		t.Fatalf("%d posts, want 1", len(posts))
	}
	want := map[string]string{
		"authenticity_token":                     "tok",
		"request[ticket_form_id]":                "360002296993",
		"request[anonymous_requester_email]":     "jane@example.com",
		"request[custom_fields][16751491592475]": "wpp_tx",
		"request[subject]":                       "Consumer privacy request: remove my personal information",
		"request[description]":                   "Please remove all personal information associated with Jane Sample in Austin, TX from Whitepages, 411.com, and PeopleSearch.",
		"commit":                                 "Submit",
	}
	for k, v := range want {
		if got := posts[0].Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if len(posts[0]) != len(want) {
		t.Errorf("posted fields = %v", posts[0])
	}
	if len(res.Fields) != 4 {
		t.Errorf("reported fields = %+v, want the four that were filled in", res.Fields)
	}
}

func TestPlaybookDryRunPostsNothing(t *testing.T) {
	site := newTicketSite(t, ticketForm, accept)
	res, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != PlaybookReady || len(res.Fields) != 4 || res.ScreenshotPath == "" {
		t.Errorf("result = %+v", res)
	}
	if n := len(site.received()); n != 0 {
		t.Errorf("dry run posted %d times", n)
	}
}

func TestPlaybookWithoutConfirmationIsUnverified(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"form shown again": formAgain,
		"confirmation only in the query": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/signin?return_to="+consumerRights, http.StatusFound)
		},
	} {
		t.Run(name, func(t *testing.T) {
			site := newTicketSite(t, ticketForm, answer)
			res, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", true)
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != PlaybookUnverified {
				t.Errorf("result = %+v", res)
			}
			if n := len(site.received()); n != 1 {
				t.Errorf("%d posts, want 1 and no retry", n)
			}
		})
	}
}

func TestPlaybookStopsAtACaptcha(t *testing.T) {
	page := strings.Replace(ticketForm, "</form>", `<div class="cf-turnstile"></div></form>`, 1)
	site := newTicketSite(t, page, accept)
	res, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != PlaybookBlocked || len(res.Fields) != 0 {
		t.Errorf("result = %+v", res)
	}
	if n := len(site.received()); n != 0 {
		t.Errorf("posted %d times past a CAPTCHA", n)
	}
}

// Cloudflare can serve its check in place of the form.
func TestPlaybookReportsACheckInsteadOfTheForm(t *testing.T) {
	orig := expectWait
	expectWait = 500 * time.Millisecond
	t.Cleanup(func() { expectWait = orig })
	site := newTicketSite(t, `<html><head><title>Just a moment...</title></head><body></body></html>`, accept)
	res, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != PlaybookBlocked || !strings.Contains(res.Detail, "Cloudflare") {
		t.Errorf("result = %+v", res)
	}
}

// The playbook's scripts skip a field that is gone without saying so.
func TestPlaybookFailsWhenAFieldIsGone(t *testing.T) {
	page := strings.Replace(ticketForm, `id="request_description"`, `id="renamed"`, 1)
	site := newTicketSite(t, page, accept)
	_, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", true)
	if err == nil || !strings.Contains(err.Error(), "firstName") {
		t.Errorf("err = %v, want one naming the detail that is not in the form", err)
	}
	if n := len(site.received()); n != 0 {
		t.Errorf("posted %d times", n)
	}
}

func TestPlaybookFailsWhenTheConfirmationAlreadyShows(t *testing.T) {
	site := newTicketSite(t, ticketForm, accept)
	p := whitepages(t, site.URL)
	for _, s := range p.Steps {
		for i := range s.Actions {
			if s.Type == "optOut" && s.Actions[i].Type == "navigate" {
				s.Actions[i].URL = site.URL + "/form" + consumerRights
			}
		}
	}
	_, err := playbookBrowser(t, texan()).RunPlaybook(p, "whitepages", true)
	if err == nil || len(site.received()) != 0 {
		t.Errorf("err = %v, posts = %d", err, len(site.received()))
	}
}

func TestPlaybookStopsWhenRedirectedOffTheSite(t *testing.T) {
	other := newTicketSite(t, ticketForm, accept)
	elsewhere := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	site := newTicketSite(t, `<html><head><meta http-equiv="refresh" content="0;url=`+elsewhere+`"></head></html>`, accept)
	_, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", true)
	if err == nil || len(other.received()) != 0 {
		t.Errorf("err = %v, posts = %d", err, len(other.received()))
	}
}

func TestPlaybookSendsChromesOwnUserAgent(t *testing.T) {
	site := newTicketSite(t, ticketForm, accept)
	if _, err := playbookBrowser(t, texan()).RunPlaybook(whitepages(t, site.URL), "whitepages", false); err != nil {
		t.Fatal(err)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if site.agent == "" || site.agent == DefaultConfig().UserAgent {
		t.Errorf("user agent = %q", site.agent)
	}
}
