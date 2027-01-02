// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// lettersServer is a Texan with a working mail account and stand-in addresses
// for the operators. The first-send card is deliberately not confirmed.
func lettersServer(t *testing.T, relay *smtptest.Relay) *Server {
	t.Helper()
	s := smokeServer(t)
	cfg := *s.getConfig()
	cfg.Profiles = slices.Clone(cfg.Profiles)
	for i := range cfg.Profiles {
		cfg.Profiles[i].Country, cfg.Profiles[i].State = "US", "TX"
	}
	cfg.Email = relay.Email("test@example.com")
	cfg.Options.Template = "tdpsa"
	cfg.Options.RateLimitMs = 1
	s.config.Store(&cfg)
	s.BrokerOverride = "test list"
	list := []broker.Broker{{ID: "spokeo", Name: "Spokeo", Email: "privacy@spokeo.com", Region: "us", Category: "people-search"}}
	for _, id := range broker.OperatorIDs {
		list = append(list, broker.Broker{ID: id, Name: id + " Inc", Email: "privacy@" + id + ".example", Region: "us", Category: "people-search", AlsoCovers: []string{id + "-two.example"}})
	}
	s.brokers().Brokers = list
	return s
}

func setOptions(s *Server, change func(*config.Config)) {
	cfg := *s.getConfig()
	change(&cfg)
	s.config.Store(&cfg)
}

func getLetters(t *testing.T, s *Server) string {
	t.Helper()
	rec := do(t, s, http.MethodGet, "/letters", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /letters: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

var shownValue = regexp.MustCompile(`name="shown" value="([0-9a-f]+)"`)

// approve posts the form as the page body shows it, with these companies ticked.
func approve(t *testing.T, s *Server, page string, ids ...string) *httptest.ResponseRecorder {
	t.Helper()
	m := shownValue.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the page has no send form")
	}
	return post(t, s, "/letters", url.Values{"shown": {m[1]}, "broker": ids})
}

func sentJob(t *testing.T, s *Server, rec *httptest.ResponseRecorder) *Job {
	t.Helper()
	id, ok := strings.CutPrefix(rec.Header().Get("Location"), "/letters?job=")
	if rec.Code != http.StatusSeeOther || !ok {
		t.Fatalf("POST /letters: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	return s.jobManager.Get(id)
}

func TestLettersPageShowsEveryLetterAndSendsNothing(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	page, _, _ := strings.Cut(getLetters(t, s), `id="everyone"`)
	for _, id := range broker.OperatorIDs {
		for _, want := range []string{"Dear " + id + " Inc privacy team,", "privacy@" + id + ".example", id + "-two.example", `value="` + id + `" checked`} {
			if !strings.Contains(page, want) {
				t.Errorf("page lacks %q", want)
			}
		}
	}
	if n := strings.Count(page, "Texas Business and Commerce Code"); n != len(broker.OperatorIDs) {
		t.Errorf("%d Texas letters, want %d", n, len(broker.OperatorIDs))
	}
	if strings.Contains(page, "privacy@spokeo.com") {
		t.Error("a company outside the operator list is on the page")
	}
	if got := relay.Recipients(); len(got) != 0 {
		t.Errorf("opening the page sent to %v", got)
	}
}

func TestLettersSendOnlyTheTickedOnes(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	job := sentJob(t, s, approve(t, s, getLetters(t, s), "infopay", "whitepages"))
	if st := waitForJob(t, job); st != JobStatusCompleted {
		t.Fatalf("job = %s", st)
	}
	got := relay.Recipients()
	slices.Sort(got)
	if !slices.Equal(got, []string{"privacy@infopay.example", "privacy@whitepages.example"}) {
		t.Fatalf("recipients = %v", got)
	}

	page := getLetters(t, s)
	if strings.Contains(page, `value="infopay"`) || !strings.Contains(page, `value="beenverified" checked`) {
		t.Error("a company already written to is still offered, or the rest are not")
	}
	if rec := approve(t, s, page, "infopay"); rec.Code != http.StatusConflict {
		t.Errorf("writing to infopay again: %d, want 409", rec.Code)
	}
	if n := len(relay.Recipients()); n != 2 {
		t.Errorf("%d letters went out, want 2", n)
	}
}

func TestLettersReportHowTheSendEnded(t *testing.T) {
	relay := smtptest.Start(t)
	relay.Reject("privacy@infopay.example", true)
	s := lettersServer(t, relay)
	rec := approve(t, s, getLetters(t, s), "infopay", "whitepages")
	waitForJob(t, sentJob(t, s, rec))
	page := do(t, s, http.MethodGet, rec.Header().Get("Location"), false).Body.String()
	if !strings.Contains(page, "1 letter sent, 1 failed.") {
		t.Error("the result is not reported")
	}
	if !strings.Contains(page, `value="infopay" checked`) {
		t.Error("a failed letter is not offered again")
	}
}

func TestLettersRefuse(t *testing.T) {
	profile := func(change func(*config.NamedProfile)) func(*Server) {
		return func(s *Server) {
			setOptions(s, func(c *config.Config) {
				c.Profiles = slices.Clone(c.Profiles)
				change(&c.Profiles[0])
			})
		}
	}
	for name, tc := range map[string]struct {
		change func(*Server)
		ids    []string
		code   int
		want   string
	}{
		"nothing ticked":        {func(*Server) {}, nil, http.StatusBadRequest, "Tick at least one company"},
		"unlisted company":      {func(*Server) {}, []string{"spokeo"}, http.StatusConflict, "changed since"},
		"details changed since": {profile(func(p *config.NamedProfile) { p.LastName = "Changed" }), []string{"infopay"}, http.StatusConflict, "changed since"},
		"address changed since": {func(s *Server) {
			b := slices.Clone(s.brokers().Brokers)
			b[1].Email = "elsewhere@example.net"
			s.brokers().Brokers = b
		}, []string{"infopay"}, http.StatusConflict, "changed since"},
		"another law's letter": {func(s *Server) { setOptions(s, func(c *config.Config) { c.Options.Template = "ccpa" }) }, []string{"infopay"}, http.StatusConflict, "Texas"},
		"no mail account":      {func(s *Server) { setOptions(s, func(c *config.Config) { c.Email = config.EmailConfig{} }) }, []string{"infopay"}, http.StatusBadRequest, "email account"},
		"dry run":              {func(s *Server) { setOptions(s, func(c *config.Config) { c.Options.DryRun = true }) }, []string{"infopay"}, http.StatusBadRequest, "dry_run"},
	} {
		t.Run(name, func(t *testing.T) {
			relay := smtptest.Start(t)
			s := lettersServer(t, relay)
			page := getLetters(t, s)
			tc.change(s)
			rec := approve(t, s, page, tc.ids...)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("got %d, want %d mentioning %q", rec.Code, tc.code, tc.want)
			}
			if got := relay.Recipients(); len(got) != 0 {
				t.Errorf("sent to %v", got)
			}
		})
	}
}

// Without a way to send, the letters can still be read but there is no button.
func TestLettersPageWithoutSending(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*config.Config)
		want   string
	}{
		"no mail account": {func(c *config.Config) { c.Email = config.EmailConfig{} }, `href="/setup/email"`},
		"manual mode":     {func(c *config.Config) { c.Email = config.EmailConfig{}; c.Options.SendMode = "manual" }, `href="/brokers/infopay/email"`},
		"wrong letter":    {func(c *config.Config) { c.Options.Template = "ccpa" }, `href="/settings`},
	} {
		t.Run(name, func(t *testing.T) {
			s := lettersServer(t, smtptest.Start(t))
			setOptions(s, tc.change)
			page := getLetters(t, s)
			if shownValue.MatchString(page) {
				t.Error("the page offers to send")
			}
			if !strings.Contains(page, tc.want) {
				t.Errorf("page lacks %q", tc.want)
			}
		})
	}
}

func TestLettersUseTheBuiltInList(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	s.BrokerOverride = ""
	s.brokers().Brokers = nil // as after "Update broker list" with a list that lacks them
	page := getLetters(t, s)
	if n := strings.Count(page, "Texas Business and Commerce Code"); n != len(broker.OperatorIDs) {
		t.Errorf("%d letters, want %d", n, len(broker.OperatorIDs))
	}
}

func TestLettersAreLinkedForUSProfilesOnly(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	home := do(t, s, http.MethodGet, "/", false).Body.String()
	if !strings.Contains(home, `<a href="/letters" class="nav-link`) || !strings.Contains(home, "Review 11 letters") {
		t.Error("Home does not lead to the letters")
	}
	setOptions(s, func(c *config.Config) {
		c.Profiles = slices.Clone(c.Profiles)
		c.Profiles[0].Country = "Germany"
	})
	if home := do(t, s, http.MethodGet, "/", false).Body.String(); strings.Contains(home, "/letters") {
		t.Error("a German profile is offered the US letters")
	}
}

func TestHomeDropsTheLettersOnceSent(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for _, id := range broker.OperatorIDs {
		if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Status: history.StatusSent, SentAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if home := do(t, s, http.MethodGet, "/", false).Body.String(); strings.Contains(home, "Review ") {
		t.Error("Home still offers letters that went out")
	}
}

func TestLettersNameTheStateWhoseLawTheyMiss(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	setOptions(s, func(c *config.Config) {
		c.Options.Template = "tdpsa"
		c.Profiles = slices.Clone(c.Profiles)
		for i := range c.Profiles {
			c.Profiles[i].State = "Virginia"
		}
	})
	if page := getLetters(t, s); !strings.Contains(page, "You live in Virginia") || !strings.Contains(page, "<code>us-va</code>") {
		t.Error("the page does not say which letter a Virginian needs")
	}
	setOptions(s, func(c *config.Config) { c.Options.Template = "gdpr" })
	if page := getLetters(t, s); strings.Contains(page, "You live in Virginia") || !strings.Contains(page, "Virginia Consumer Data Protection Act") {
		t.Error("the default template does not send a Virginian the Virginia letter")
	}
}

func TestSettingsSayWhichStateLetterGoesOut(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for state, want := range map[string]string{"VA": "Virginia Consumer Data Protection Act", "Ohio": "sends the generic letter"} {
		setOptions(s, func(c *config.Config) {
			c.Profiles = slices.Clone(c.Profiles)
			for i := range c.Profiles {
				c.Profiles[i].State = state
			}
		})
		if rec := do(t, s, http.MethodGet, "/settings", false); !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: settings page lacks %q", state, want)
		}
	}
}

func TestSetupPicksTheTexasLetter(t *testing.T) {
	for _, tc := range []struct{ country, state, want string }{
		{"US", "TX", "tdpsa"}, {"United States", " texas ", "tdpsa"}, {"US", "Ohio", "gdpr"}, {"Germany", "TX", "gdpr"}, {"", "TX", "tdpsa"},
	} {
		t.Run(tc.country+"/"+tc.state, func(t *testing.T) {
			c, s := newWizardClient(t)
			c.get("/setup/profile")
			c.post("/setup/profile", url.Values{"first_name": {"Ada"}, "last_name": {"Lovelace"}, "email": {"ada@example.com"}, "country": {tc.country}, "state": {tc.state}, "city": {"Austin"}})
			c.post("/setup/email", url.Values{"manual": {"1"}})
			done := c.get("/setup/complete")
			saved, err := config.Load(s.configPath)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Options.Template != tc.want {
				t.Errorf("template = %q, want %q", saved.Options.Template, tc.want)
			}
			if got, want := strings.Contains(done, `href="/letters"`), tc.country != "Germany"; got != want {
				t.Errorf("last step links to the letters: %v, want %v", got, want)
			}
		})
	}
}

// An address that bounced must not be written to again.
func TestLettersSkipBouncedAddresses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	builtIn, err := broker.BuiltIn()
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.AddDeadEmails(broker.DeadEmail{Email: builtIn.FindByID("infopay").Email, Reason: "no such user", Date: "2026-12-01"}); err != nil {
		t.Fatal(err)
	}
	s := lettersServer(t, smtptest.Start(t))
	s.BrokerOverride = ""
	page := getLetters(t, s)
	if strings.Contains(page, `value="infopay"`) || !strings.Contains(page, `value="intelius" checked`) {
		t.Error("the bounced company is still offered, or the others are not")
	}
}
