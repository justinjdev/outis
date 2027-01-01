// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"io"
	"mime/quotedprintable"
	"net/mail"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/smtptest"
)

// sendingLetters starts three letters under the options start sets, and holds
// the first one back.
func sendingLetters(t *testing.T, start func(*config.Config)) (*Server, *smtptest.Relay, *smtptest.Held, *Job) {
	t.Helper()
	relay := smtptest.Start(t)
	held := relay.Hold(t)
	s := lettersServer(t, relay)
	cfg := s.getConfig().Clone()
	cfg.Email.SMTP.Port = held.Port
	cfg.Profiles[0].Address = "1 Made-up Street"
	start(cfg)
	for i := range s.brokers().Brokers {
		s.brokers().Brokers[i].Language = "de" // for the German letter, which can carry an English copy
	}
	s.useConfig(cfg)
	if err := s.saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	job := sentJob(t, s, approve(t, s, getLetters(t, s), broker.OperatorIDs[:3]...))
	for held.Connections.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	return s, relay, held, job
}

func outsideEdit(t *testing.T, s *Server, change func(*config.Config)) {
	t.Helper()
	if err := config.Update(s.configPath, func(c *config.Config) error { change(c); return nil }); err != nil {
		t.Fatal(err)
	}
}

func letterBodies(t *testing.T, relay *smtptest.Relay) (out []string) {
	t.Helper()
	for _, raw := range relay.Data() {
		m, err := mail.ReadMessage(strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		body := m.Body
		if m.Header.Get("Content-Transfer-Encoding") == "quoted-printable" {
			body = quotedprintable.NewReader(body)
		}
		b, err := io.ReadAll(body)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

// Every letter of a send is the one approved, whatever happens to the settings
// that shape letters meanwhile.
func TestLettersStayAsApproved(t *testing.T) {
	for name, c := range map[string]struct {
		start, change func(*config.Config)
		form          url.Values // change, on the Settings page
		never         string     // what only a letter under the new settings says
	}{
		"minimal_details": {
			func(c *config.Config) { c.Options.MinimalDetails = true }, func(c *config.Config) { c.Options.MinimalDetails = false },
			url.Values{"template": {"tdpsa"}}, "1 Made-up Street",
		},
		"custom template": {
			func(c *config.Config) {
				c.Options.Template, c.Options.CustomTemplate = "custom", "Dear {{.BrokerName}}, old words."
			},
			func(c *config.Config) { c.Options.CustomTemplate = "Dear {{.BrokerName}}, new words." },
			url.Values{"template": {"custom"}, "custom_template": {"Dear {{.BrokerName}}, new words."}}, "new words",
		},
		"english_copy": {
			func(c *config.Config) {
				c.Options.Template, c.Profiles[0].Country, c.Profiles[0].State = "gdpr", "DE", ""
			},
			func(c *config.Config) { c.Options.EnglishCopy = []string{config.CopyRemoval} },
			url.Values{"template": {"gdpr"}, "english_copy_form": {"1"}, "english_copy_removal": {"1"}}, "English version",
		},
	} {
		for _, how := range []string{"on the page", "in the file"} {
			t.Run(name+" "+how, func(t *testing.T) {
				s, relay, held, job := sendingLetters(t, c.start)
				if how == "on the page" {
					form := url.Values{"rate_limit_ms": {"1"}, "daily_send_limit": {"50"}, "broker_list": {"full"}}
					for k, v := range c.form {
						form[k] = v
					}
					if rec := post(t, s, "/settings/options", form); !strings.Contains(rec.Body.String(), "Request options saved.") {
						t.Fatal("not saved")
					}
				} else {
					outsideEdit(t, s, c.change)
					s.refreshConfig()
				}
				held.Release()
				waitForJob(t, job)
				got := letterBodies(t, relay)
				if len(got) != 3 {
					t.Fatalf("%d letters out, job %+v", len(got), job)
				}
				for i, body := range got {
					if strings.Contains(body, c.never) {
						t.Errorf("letter %d says %q", i+1, c.never)
					}
				}
				p, b := s.getConfig().GetProfiles()[0], s.brokers().Brokers[1]
				if m, err := s.letterFor(p, b).Render(s.tmplEngine, p.Profile, b); err != nil || !strings.Contains(m.Body, c.never) {
					t.Errorf("the change would not show in a new letter: %v", err)
				}
			})
		}
	}
}
