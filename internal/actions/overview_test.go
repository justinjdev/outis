// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

func stepIDs(steps []SetupStep) (ids []string) {
	for _, s := range steps {
		ids = append(ids, s.ID)
	}
	return ids
}

func TestOverviewBeforeSetup(t *testing.T) {
	e := testEnv(t)
	e.Cfg = nil
	o, err := e.Overview(config.NamedProfile{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepIDs(o.Setup); !slices.Equal(got, []string{"profile", "mail", "mailbox"}) || len(o.Groups) != 0 {
		t.Errorf("steps %v, %d groups", got, len(o.Groups))
	}
	for _, s := range o.Setup {
		if (s.Page != "") != (s.ID != "profile") {
			t.Errorf("%s is done on page %q", s.ID, s.Page)
		}
	}
}

func TestSetupLeft(t *testing.T) {
	e := testEnv(t)
	p := config.NamedProfile{ID: "default", Profile: config.Profile{FirstName: "Pat", LastName: "Example", Email: "pat@example.org", Country: "US", State: "TX"}}
	e.Cfg = &config.Config{
		Profiles: []config.NamedProfile{p},
		Email:    config.EmailConfig{From: "pat@example.org", SMTP: config.SMTPConfig{Host: "mail.example", Port: 587, Username: "pat", Password: "x"}},
		Inbox:    config.InboxConfig{Enabled: true},
		Options:  config.Options{Template: "tdpsa"},
	}
	if got := e.SetupLeft(p); len(got) != 0 {
		t.Errorf("finished, but left: %v", got)
	}
	e.Cfg.Options.Template = "ccpa"
	if got := stepIDs(e.SetupLeft(p)); !slices.Equal(got, []string{"law"}) {
		t.Errorf("another state's letter: %v", got)
	}
	e.Cfg.Options.Template, e.Cfg.Email, e.Cfg.PassphraseProtected = "tdpsa", config.EmailConfig{}, true
	config.SetPassphrase("")
	if got := stepIDs(e.SetupLeft(p)); !slices.Equal(got, []string{"unlock", "mail"}) {
		t.Errorf("locked and without mail: %v", got)
	}
	e.Cfg.PassphraseProtected, e.Cfg.Options.SendMode = false, "manual"
	if got := e.SetupLeft(p); !slices.Equal(stepIDs(got), []string{"manual"}) || got[0].Optional || got[0].Page != "mail" {
		t.Errorf("Outis sends nothing while the person does it by hand: %v", got)
	}
	e.Cfg.Options.SendMode, e.Cfg.Options.DryRun = "", true
	e.Cfg.Email = config.EmailConfig{From: "pat@example.org", SMTP: config.SMTPConfig{Host: "mail.example", Port: 587, Username: "pat", Password: "x"}}
	if got := e.SetupLeft(p); !slices.Equal(stepIDs(got), []string{"dryrun"}) || got[0].Optional || got[0].Page != "" {
		t.Errorf("a test run sends nothing: %v", got)
	}
}

// Every company is listed, however many. Outside the United States the groups
// are the rows of the home page there.
func TestOverviewIsUncut(t *testing.T) {
	for _, country := range []string{"US", "Norway"} {
		e := testEnv(t)
		p := config.NamedProfile{ID: "default", Profile: config.Profile{FirstName: "Pat", LastName: "Example", Email: "pat@example.org", Country: country}}
		e.Cfg = &config.Config{Profiles: []config.NamedProfile{p}}
		e.BrokerOverride = "test list"
		e.Brokers = &broker.BrokerDatabase{}
		for i := range 70 {
			e.Brokers.Brokers = append(e.Brokers.Brokers, broker.Broker{ID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("C %d", i), Email: "privacy@c.example", Region: "global"})
		}
		if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: "c0", BrokerName: "C 0", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		o, err := e.Overview(p, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if country != "US" {
			if len(o.Groups) != 5 || o.Written != 1 || o.Unwritten != 69 {
				t.Errorf("%s: %+v", country, o)
			}
			if err := e.Store.OverridePipelineStatus("default", "c0", history.PipelineAwaitingResponse); err != nil {
				t.Fatal(err)
			}
			if o, err = e.Overview(p, time.Now()); err != nil || len(o.In(LedgerWaiting).Companies) != 1 || o.In(LedgerWaiting).Companies[0].Name != "C 0" {
				t.Errorf("%s: %+v, %v", country, o.Groups, err)
			}
			continue
		}
		if len(o.In(GroupNew).Companies) != 69 || len(o.In(GroupWaiting).Companies) != 1 || o.Unwritten != 69 {
			t.Errorf("%s: %d new, %d waiting, %d unwritten", country, len(o.In(GroupNew).Companies), len(o.In(GroupWaiting).Companies), o.Unwritten)
		}
	}
}

func TestOverviewReportsAnUnreadableHistory(t *testing.T) {
	e := testEnv(t)
	p := config.NamedProfile{ID: "default", Profile: config.Profile{FirstName: "Pat"}}
	e.Cfg = &config.Config{Profiles: []config.NamedProfile{p}}
	_ = e.Store.Close()
	if _, err := e.Overview(p, time.Now()); err == nil {
		t.Error("everyone would look unwritten")
	}
}
