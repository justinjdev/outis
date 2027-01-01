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

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
)

// A config.yaml with a typo still holds the person's details: no form may
// replace it with what the server remembers.
func TestFormsKeepABrokenConfigFile(t *testing.T) {
	person := url.Values{"first_name": {"Anna"}, "last_name": {"P"}, "email": {"anna@example.com"}}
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
