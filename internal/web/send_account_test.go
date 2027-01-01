// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"os"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/smtptest"
)

// The approval named the account: letters don't go on from another one, nor
// from one that was removed.
func TestSendStopsWhenTheMailAccountChanges(t *testing.T) {
	elsewhere := smtptest.Start(t)
	for name, c := range map[string]struct {
		change func(*config.Config)
		text   string
	}{
		"removed":        {func(c *config.Config) { c.Email, c.Options.SendMode = config.EmailConfig{}, "manual" }, "the email account was removed. 2 not written to."},
		"another sender": {func(c *config.Config) { c.Email.From = "other@example.com" }, "the email account was changed. 2 not written to."},
		"another server": {func(c *config.Config) { c.Email.SMTP.Port = elsewhere.Port }, "the email account was changed. 2 not"},
	} {
		for _, how := range []string{"on the page", "in the file"} {
			t.Run(name+" "+how, func(t *testing.T) {
				s, relay, held, job := sendingLetters(t, func(*config.Config) {})
				if how == "on the page" {
					if err := s.act().Update(func(cfg *config.Config) error { c.change(cfg); return nil }); err != nil {
						t.Fatal(err)
					}
				} else {
					outsideEdit(t, s, c.change)
				}
				held.Release()
				waitForJob(t, job)
				if n := len(relay.Data()); n != 1 || job.Sent != 1 || !strings.Contains(job.Error, c.text) || len(elsewhere.Data()) != 0 {
					t.Errorf("%d out, job %+v", n, job)
				}
			})
		}
	}
}

func TestWebSendStopsWhenTheSettingsCantBeRead(t *testing.T) {
	for name, damage := range map[string]func(path string) error{
		"a typo":  func(path string) error { return os.WriteFile(path, []byte("options: ["), 0o600) },
		"no file": os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			s, relay, held, job := sendingLetters(t, func(*config.Config) {})
			if err := damage(s.configPath); err != nil {
				t.Fatal(err)
			}
			held.Release()
			waitForJob(t, job)
			if n := len(relay.Data()); n != 1 || !strings.Contains(job.Error, "can’t read its settings any more. 2 not written to.") {
				t.Errorf("%d out, job %+v", n, job)
			}
		})
	}
}
