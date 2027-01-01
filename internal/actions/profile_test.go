// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/testenv"
)

func pat() config.Profile {
	return config.Profile{FirstName: "Pat", LastName: "Example", Email: "pat@example.org"}
}

func TestCheckProfile(t *testing.T) {
	e := &Env{}
	in := pat()
	in.FirstName, in.Country, in.NameVariants = " Pat ", "Norway", []string{" P. Example ", " "}
	p, errs := e.CheckProfile(in)
	if len(errs) != 0 || p.FirstName != "Pat" || p.Country != "NO" || !reflect.DeepEqual(p.NameVariants, []string{"P. Example"}) {
		t.Errorf("%+v %v", p, errs)
	}
	if in.NameVariants[0] != " P. Example " {
		t.Error("the caller's list was changed in place")
	}
	_, errs = e.CheckProfile(config.Profile{Email: "nope", Country: "Atlantis", AdditionalEmails: []string{"x"}, Phone: "1"})
	for _, field := range []string{"first_name", "last_name", "email", "country", "additional_emails", "phone"} {
		if errs[field] == "" {
			t.Errorf("%s was accepted", field)
		}
	}
}

func TestSaveFirstProfileGetsSetupDefaults(t *testing.T) {
	for _, c := range []struct {
		country, state, template string
		regions                  []string
	}{{"NO", "", "gdpr", []string{"eu"}}, {"US", "TX", "tdpsa", nil}, {"US", "OH", "gdpr", nil}} {
		dir := t.TempDir()
		testenv.SetHome(t, dir)
		e := load(t, filepath.Join(dir, "config.yaml"))
		p := pat()
		p.Country, p.State = c.country, c.state
		if err := e.SaveProfile("default", p); err != nil {
			t.Fatal(err)
		}
		saved, err := config.Load(e.ConfigPath)
		if err != nil {
			t.Fatal(err)
		}
		if o := saved.Options; o.Template != c.template || !reflect.DeepEqual(o.Regions, c.regions) || !saved.Social.Asked() || saved.PrimaryProfile().FirstName != "Pat" {
			t.Errorf("%s %s: %+v", c.country, c.state, saved)
		}
	}
}

func TestSaveFirstProfileRefusesAnIDThatBreaksTheCookie(t *testing.T) {
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	e := load(t, filepath.Join(dir, "config.yaml"))
	if err := e.SaveProfile("Påt", pat()); refusal(err) != Invalid || e.Cfg != nil {
		t.Errorf("saved: %v", err)
	}
}

// The mail account can be connected before anyone's details are saved.
func TestSaveFirstProfileKeepsItsMailAccount(t *testing.T) {
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	path := filepath.Join(dir, "config.yaml")
	own := &config.MailConfig{Email: &config.EmailConfig{From: "own@example.org", SMTP: config.SMTPConfig{Host: "mail.example", Port: 587, Password: "made-up"}}}
	if err := config.Save(path, &config.Config{Profiles: []config.NamedProfile{{ID: "default", Mail: own}}}); err != nil {
		t.Fatal(err)
	}
	e := load(t, path)
	if err := e.SaveProfile("default", pat()); err != nil {
		t.Fatal(err)
	}
	if p := e.Cfg.Profiles[0]; p.FirstName != "Pat" || !reflect.DeepEqual(p.Mail, own) {
		t.Errorf("profile = %+v", p)
	}
}

func TestSaveProfileKeepsTheRest(t *testing.T) {
	e := testEnv(t)
	own := &config.MailConfig{Email: &config.EmailConfig{From: "own@example.org", SMTP: config.SMTPConfig{Host: "mail.example", Port: 587, Password: "made-up"}}}
	if err := e.Update(func(c *config.Config) error {
		c.Profiles = []config.NamedProfile{{ID: "pat", Profile: pat(), Mail: own}, {ID: "sam", Profile: pat()}}
		c.Options.Template = "ccpa"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := pat()
	p.City, p.Country = "Oslo", "NO"
	// another setting saved meanwhile is no reason to refuse, and isn't lost
	if err := config.Update(e.ConfigPath, func(c *config.Config) error { c.Options.DailySendLimit = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.SaveProfile("pat", p); err != nil {
		t.Fatal(err)
	}
	c := e.Cfg
	if c.Profiles[0].City != "Oslo" || !reflect.DeepEqual(c.Profiles[0].Mail, own) || c.Profiles[1].City != "" {
		t.Errorf("profiles = %+v", c.Profiles)
	}
	if c.Options.DailySendLimit != 7 || c.Options.Template != "ccpa" || c.Options.Regions != nil {
		t.Errorf("options = %+v", c.Options)
	}

	if err := config.Update(e.ConfigPath, func(c *config.Config) error { c.Profiles[0].Phone = "+47 22 00 00 00"; return nil }); err != nil {
		t.Fatal(err)
	}
	p.City = "Bergen"
	if err := e.SaveProfile("pat", p); refusal(err) != Changed {
		t.Errorf("over a profile changed meanwhile: %v", err)
	}
	if err := e.SaveProfile("nobody", p); refusal(err) != Invalid {
		t.Errorf("unknown profile: %v", err)
	}
	if err := e.SaveProfile("pat", config.Profile{}); refusal(err) != Invalid || !strings.Contains(err.Error(), "first_name") {
		t.Errorf("empty profile: %v", err)
	}
}
