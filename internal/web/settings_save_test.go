// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/smtptest"
)

// A config.yaml with a typo still holds the person's details: no form may
// replace it with what the server remembers.
func TestFormsKeepABrokenConfigFile(t *testing.T) {
	person := url.Values{"first_name": {"Anna"}, "last_name": {"P"}, "email": {"anna@example.com"}, "country": {"DE"}, "city": {"Berlin"}}
	for name, c := range map[string]struct {
		target string
		form   url.Values
	}{
		"options":        {"/settings/options", validOptions()},
		"inbox":          {"/settings/inbox", url.Values{"mail_provider": {"fastmail"}, "mail_address": {"a@b.co"}, "mail_username": {"a@b.co"}, "mail_password": {"pw"}}},
		"inbox off":      {"/settings/inbox", url.Values{"disable": {"1"}}},
		"AI replies":     {"/settings/ai", url.Values{"action": {"key"}, "key": {"made-up"}}},
		"automation off": {"/settings/automation", url.Values{"action": {"disable"}}},
		"interval":       {"/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"4"}}},
		"new profile":    {"/settings/profiles/new", person},
		"edit profile":   {"/settings/profiles/spouse/edit", person},
		"delete profile": {"/settings/profiles/spouse/delete", nil},
		"setup":          {"/setup/complete", nil},
		"form reply":     {"/letters/form-reply", url.Values{"action": {"approve"}, "wording": {formreply.Digest()}}},
		"exclude":        {"/api/brokers/spokeo/exclude", nil},
		"first send":     {"/api/send-gate", url.Values{"scope": {"all"}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := smokeServer(t)
			cfg := *s.getConfig()
			cfg.Schedule.Enabled = true
			s.config.Store(&cfg)
			broken := "options: ["
			if err := os.WriteFile(s.configPath, []byte(broken), 0o600); err != nil {
				t.Fatal(err)
			}
			var rec *httptest.ResponseRecorder
			if name == "setup" {
				rec = completeSetup(t, s, config.Profile{FirstName: "Jane", LastName: "Doe", Email: "jane@example.com"})
			} else {
				rec = post(t, s, c.target, c.form)
			}
			if got, _ := os.ReadFile(s.configPath); string(got) != broken {
				t.Errorf("the file was overwritten: %.100s", got)
			}
			if s.getConfig() != &cfg {
				t.Error("the server uses what it could not save")
			}
			if !strings.Contains(rec.Body.String(), "failed to parse config file") {
				t.Errorf("%d, and no word of it: %.300s", rec.Code, rec.Body.String())
			}
		})
	}
}

func completeSetup(t *testing.T, s *Server, p config.Profile) *httptest.ResponseRecorder {
	t.Helper()
	id, err := s.sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	s.sessions.Update(id, func(sess *Session) { sess.Profile, sess.ManualSend, sess.Step = p, true, "complete" })
	req := httptest.NewRequest(http.MethodGet, "/setup/complete", nil)
	req.AddCookie(&http.Cookie{Name: "outis_session", Value: id}) //nolint:gosec // test client cookie
	rec := httptest.NewRecorder()
	s.handleSetupComplete(rec, req)
	return rec
}

// The form takes what config.RuleFor calls in range, and no more: a huge wait
// wraps to none at all.
func TestSettingsFormsHaveMaximums(t *testing.T) {
	s := newTestServer(t, testConfig())
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	before := s.getConfig()
	for name, over := range map[string]string{"rate_limit_ms": "3600001", "daily_send_limit": "10001", "resend_after_days": "3651"} {
		form := validOptions()
		form.Set(name, over)
		if body := postOptions(t, s, form).Body.String(); !strings.Contains(body, "not a whole number from") || s.getConfig() != before {
			t.Errorf("%s=%s was saved", name, over)
		}
	}
	auto := func(limit string) string {
		return post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"6"}, "daily_limit": {limit}}).Body.String()
	}
	if !strings.Contains(auto("10001"), "not a whole number from") || s.getConfig() != before {
		t.Error("the automation form took 10001 a day")
	}

	form := validOptions()
	form.Set("rate_limit_ms", "3600000")
	form.Set("daily_send_limit", "10000")
	form.Set("resend_after_days", "3650")
	postOptions(t, s, form)
	auto("10000")
	c := s.getConfig()
	if c.Options.RateLimitMs != 3600000 || c.Options.DailySendLimit != 10000 || c.Options.ResendAfterDays != 3650 || c.Schedule.DailyLimit != 10000 {
		t.Errorf("the maximums themselves were refused: %+v %+v", c.Options, c.Schedule)
	}
}

// A file edited by hand can hold more than the forms take. Saving something
// else must still work, and the value stays.
func TestFormsKeepAValueAboveTheMaximum(t *testing.T) {
	s := newTestServer(t, testConfig())
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	setOptions(s, func(c *config.Config) {
		c.Options.RateLimitMs, c.Options.DailySendLimit, c.Options.ResendAfterDays = 4000000, 20000, 9999
		c.Schedule.DailyLimit = 30000
		c.AIReplies.MonthlyLimit = 5000
	})
	form := validOptions()
	form.Set("rate_limit_ms", "4000000")
	form.Set("daily_send_limit", "20000")
	form.Set("resend_after_days", "9999")
	form.Set("followup", "1")
	if body := postOptions(t, s, form).Body.String(); !strings.Contains(body, "Request options saved") {
		t.Error("the options form was refused")
	}
	post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"4"}, "daily_limit": {"20000"}}) // the lower one is shown
	post(t, s, "/settings/ai", url.Values{"action": {"save"}, "limit": {"5000"}, "allow": {"phone"}})
	if body := do(t, s, http.MethodGet, "/settings", false).Body.String(); !strings.Contains(body, `min="1" max="5000" step="any" value="5000"`) {
		t.Error("the browser refuses the AI limit that is saved")
	}
	c := s.getConfig()
	if c.Options.RateLimitMs != 4000000 || c.Options.DailySendLimit != 20000 || c.Options.ResendAfterDays != 9999 || !c.Options.FollowUp ||
		c.Schedule.DailyLimit != 20000 || c.Schedule.IntervalHours != 4 || c.AIReplies.MonthlyLimit != 5000 || len(c.AIReplies.Allow) != 1 {
		t.Errorf("%+v %+v %+v", c.Options, c.Schedule, c.AIReplies)
	}
	post(t, s, "/settings/ai", url.Values{"action": {"save"}, "limit": {"4000"}})
	post(t, s, "/settings/ai", url.Values{"action": {"save"}, "limit": {"NaN"}})
	if s.getConfig() != c {
		t.Error("a changed value above the maximum was saved")
	}
}

// The interval form saves its own fields and keeps what another window saved.
func TestIntervalFormOverAnotherSave(t *testing.T) {
	s := smokeServer(t)
	if err := s.saveConfig(s.getConfig()); err != nil {
		t.Fatal(err)
	}
	s.cfgMu.Lock() // the form has read the settings by the time it waits for this
	done := make(chan struct{})
	go func() {
		defer close(done)
		post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"4"}, "automation_task": {"check"}, "daily_limit": {"60"}})
	}()
	time.Sleep(200 * time.Millisecond)
	err := config.Update(s.configPath, func(c *config.Config) error {
		c.Options.FollowUp, c.Schedule.IntervalHours, c.Schedule.DailyLimit = true, 12, 9
		return nil
	})
	s.cfgMu.Unlock()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if c := s.getConfig(); !c.Options.FollowUp || c.Schedule.IntervalHours != 4 || c.Schedule.DailyLimit != 60 {
		t.Errorf("%+v %+v", c.Options, c.Schedule)
	}
}

// Sending by hand hides the first-send gate, so no form may turn it off while
// automatic runs write to companies.
func TestFormsDontStartUnconfirmedLetters(t *testing.T) {
	s := gatedServer(t, smtptest.Start(t))
	setOptions(s, func(c *config.Config) { c.Options.SendMode = "manual" })
	post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"6"}, "automation_task": {"send"}})
	before := s.getConfig()
	if !before.Schedule.SendRequests {
		t.Fatal("nothing goes out while sending by hand, so this is no start")
	}
	if body := postOptions(t, s, validOptions()).Body.String(); !strings.Contains(body, "First turn their letters off") {
		t.Error("the options form doesn't say why")
	}
	id, err := s.sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	s.sessions.Update(id, func(sess *Session) {
		sess.Profile, sess.Email = before.PrimaryProfile().Profile, smtptest.Start(t).Email("test@example.com")
	})
	req := httptest.NewRequest(http.MethodGet, "/setup/complete", nil)
	req.AddCookie(&http.Cookie{Name: "outis_session", Value: id}) //nolint:gosec // test client cookie
	rec := httptest.NewRecorder()
	s.handleSetupComplete(rec, req)
	body := rec.Body.String()
	for _, want := range []string{"Connect Your Email", "Nothing was saved.", "First turn their letters off", "Check my mailbox only"} {
		if !strings.Contains(body, want) {
			t.Errorf("setup: no %q", want)
		}
	}
	if rec.Code != http.StatusConflict || s.sessions.Get(id) == nil {
		t.Errorf("setup: %d, session %v", rec.Code, s.sessions.Get(id))
	}
	if s.getConfig() != before {
		t.Errorf("letters were started: %+v", s.getConfig().Options)
	}
}

// The form shows the lower of the two limits. Saving that number makes it the
// limit, so raising the other one later doesn't bring the old one back.
func TestTheShownLimitIsSaved(t *testing.T) {
	s := newTestServer(t, testConfig())
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	setOptions(s, func(c *config.Config) { c.Options.DailySendLimit, c.Schedule.DailyLimit = 80, 100 })
	post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"6"}, "daily_limit": {"80"}})
	if got := s.getConfig().Schedule.DailyLimit; got != 80 {
		t.Errorf("saved %d", got)
	}
}
