// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/template"
	"github.com/justinjdev/outis/internal/testenv"
)

const twoBrokers = `brokers:
  - {id: acme, name: Acme Data, email: privacy@acme.example, region: global, category: marketing}
  - {id: beta, name: Beta Data, email: privacy@beta.example, region: global, category: marketing}
`

// testEnv is Load on a made-up person, list and history in a temporary folder.
func testEnv(t *testing.T) *Env {
	t.Helper()
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	path := filepath.Join(dir, "config.yaml")
	cfg := &config.Config{Profiles: []config.NamedProfile{{ID: config.DefaultProfileID, Profile: config.Profile{FirstName: "Test", LastName: "Person", Email: "test@example.com"}}}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	return load(t, path)
}

func load(t *testing.T, path string) *Env {
	t.Helper()
	list := filepath.Join(t.TempDir(), "brokers.yaml")
	if err := os.WriteFile(list, []byte(twoBrokers), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := history.NewStore(history.DBPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e, err := Load(path, list, store, "mcp:test")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestLoadWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	path := filepath.Join(dir, "config.yaml")
	e := load(t, path)
	if e.Cfg != nil || e.DataDir != dir || e.By != "mcp:test" || len(e.Brokers.Brokers) != 2 || e.Engine == nil {
		t.Fatalf("env = %+v", e)
	}
	rows, err := e.BrokersFor(config.DefaultProfileID, BrokerQuery{})
	if err != nil || len(rows) != 2 {
		t.Errorf("rows before setup = %v, %v", rows, err)
	}

	// the first save makes the file, and the env goes on with it
	if err := e.Update(func(c *config.Config) error {
		c.Profiles = []config.NamedProfile{{ID: "default", Profile: config.Profile{FirstName: "Test", LastName: "Person", Email: "test@example.com"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if e.Cfg == nil || !e.Cfg.HasProfile() || e.Cfg.Options.Template == "" {
		t.Errorf("config after the first save = %+v", e.Cfg)
	}
}

func TestLoadReportsBrokenConfig(t *testing.T) {
	e := testEnv(t)
	if err := os.WriteFile(e.ConfigPath, []byte("options: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(e.ConfigPath, "", e.Store, "mcp:test"); err == nil {
		t.Error("a config that can't be read must not look like one that isn't there")
	}
	if e.Update(func(*config.Config) error { return nil }) == nil {
		t.Error("a config that can't be read was overwritten")
	}
}

func TestUpdateKeepsOtherWritesAndSavesNothingOnError(t *testing.T) {
	e := testEnv(t)
	if err := config.Update(e.ConfigPath, func(c *config.Config) error { c.Options.DailySendLimit = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.Update(func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil {
		t.Fatal(err)
	}
	no := errors.New("no")
	if err := e.Update(func(c *config.Config) error { c.Options.DailySendLimit = 99; return no }); !errors.Is(err, no) {
		t.Errorf("err = %v", err)
	}
	saved, err := config.Load(e.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*config.Config{"saved": saved, "in use": e.Cfg} {
		if c.Options.DailySendLimit != 7 || !c.Options.FollowUp {
			t.Errorf("%s: %+v", name, c.Options)
		}
	}
}

func TestLetterFor(t *testing.T) {
	e := testEnv(t)
	p := e.Cfg.GetProfiles()[0]
	if got := e.LetterFor(p, e.Brokers.Brokers[0]); got.Template != "gdpr" || !got.Original.IsZero() {
		t.Errorf("letter = %+v", got)
	}
	e.Cfg = nil
	if got := e.LetterFor(p, e.Brokers.Brokers[0]).Template; got != "gdpr" {
		t.Errorf("letter without a config = %q", got)
	}
}

// Without the history everyone looks unwritten, so a caller must hear about it.
func TestHistoryErrorsAreReturned(t *testing.T) {
	e := testEnv(t)
	p := e.Cfg.GetProfiles()[0]
	if err := e.Store.Add(&history.Record{ProfileID: p.ID, BrokerID: "acme", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.BrokersFor(p.ID, BrokerQuery{Status: "eligible"})
	if err != nil || len(rows) != 1 || rows[0].ID != "beta" {
		t.Fatalf("eligible = %+v, %v", rows, err)
	}
	if st, err := e.Stats(p.ID); err != nil || st != (Stats{TotalBrokers: 2, Sent: 1, Pending: 1}) {
		t.Errorf("stats = %+v, %v", st, err)
	}

	_ = e.Store.Close()
	for name, read := range map[string]func() error{
		"BrokersFor":     func() error { _, err := e.BrokersFor(p.ID, BrokerQuery{}); return err },
		"BrokerRow":      func() error { _, _, err := e.BrokerRow(p.ID, "acme"); return err },
		"EveryoneRows":   func() error { _, err := e.EveryoneRows(p.ID); return err },
		"OperatorRows":   func() error { e := *e; e.BrokerOverride = ""; _, err := e.OperatorRows(p.ID); return err },
		"FormRows":       func() error { _, _, err := e.FormRows(p); return err },
		"LatestRequests": func() error { _, err := e.LatestRequests(p.ID); return err },
		"Stats":          func() error { _, err := e.Stats(p.ID); return err },
		"ListingCounts":  func() error { _, _, err := e.ListingCounts(p.ID); return err },
	} {
		if read() == nil {
			t.Errorf("%s dropped the history error", name)
		}
	}
}

func TestHold(t *testing.T) {
	e := testEnv(t)
	busy := func(err error) bool {
		var r Refusal
		return errors.As(err, &r) && r.Kind == Busy && r.Text != ""
	}

	other, ok, err := schedule.TryLock(e.DataDir) // the lock is per open file, so this is what another process does
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if _, err := e.Hold("default"); !busy(err) {
		t.Errorf("with the lock taken: %v", err)
	}
	other()

	e.Busy = func(id string) bool { return id == "default" }
	if _, err := e.Hold("default"); !busy(err) {
		t.Errorf("with a send of its own: %v", err)
	}
	release, err := e.Hold("spouse") // also shows that the refusal let go of the lock
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Hold("spouse"); !busy(err) {
		t.Errorf("held twice: %v", err)
	}
	release()

	e.DataDir = filepath.Join(e.DataDir, "missing")
	if _, err := e.Hold("spouse"); err == nil || busy(err) {
		t.Errorf("a lock that can't be opened: %v", err)
	}
}

func TestSendGatedUntilConfirmedOrSent(t *testing.T) {
	e := testEnv(t)
	check := func(when string, one, anyone, cycle bool) {
		t.Helper()
		got1, err1 := e.SendGated("default")
		got2, err2 := e.AnySendGated()
		got3, err3 := e.CycleGated()
		if got1 != one || got2 != anyone || got3 != cycle || errors.Join(err1, err2, err3) != nil {
			t.Errorf("%s: %v %v, %v %v, %v %v", when, got1, err1, got2, err2, got3, err3)
		}
	}
	check("a new profile, no cycle sending for it", true, true, false)
	e.Cfg.Schedule.AllBrokers = []string{"default"}
	check("a new profile with a cycle", true, true, true)
	e.Cfg.Options.NoticesSeen = []string{SendGateID("default")}
	check("confirmed", false, false, false)

	e.Cfg.Options.NoticesSeen = nil
	_ = e.Store.Close()
	for name, gated := range map[string]func() (bool, error){
		"SendGated": func() (bool, error) { return e.SendGated("default") }, "AnySendGated": e.AnySendGated, "CycleGated": e.CycleGated,
	} {
		if ok, err := gated(); err == nil || !ok {
			t.Errorf("%s with an unreadable history = %v, %v", name, ok, err)
		}
	}
	e.Cfg = nil
	check("no config", false, false, false)
}

func refusal(err error) RefusalKind {
	var r Refusal
	if errors.As(err, &r) && r.Text != "" {
		return r.Kind
	}
	return ""
}

// What was saved must still load, or Outis does not start again.
func TestUpdateChecksBeforeSaving(t *testing.T) {
	e := testEnv(t)
	before, err := os.ReadFile(e.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*config.Config){
		"broken letter":       func(c *config.Config) { c.Options.CustomTemplate = "Hello {{.Nope" },
		"unknown field":       func(c *config.Config) { c.Options.CustomTemplate = "Hello {{.Nope}}" },
		"custom without text": func(c *config.Config) { c.Options.Template = template.CustomName },
		"no name":             func(c *config.Config) { c.Profiles[0].FirstName = "" },
		"same ID twice":       func(c *config.Config) { c.Profiles = append(c.Profiles, c.Profiles[0]) },
		"missing list":        func(c *config.Config) { c.Options.BrokerFile = filepath.Join(e.DataDir, "missing.yaml") },
	} {
		e := *e
		e.BrokerOverride = ""
		e.Update = e.updateFile
		if err := e.Update(func(c *config.Config) error { change(c); return nil }); refusal(err) != Invalid {
			t.Errorf("%s: %v", name, err)
		}
		if after, _ := os.ReadFile(e.ConfigPath); string(after) != string(before) {
			t.Fatalf("%s was saved", name)
		}
	}
}

// The test person has no mail account yet. That is no reason to refuse other
// settings, but a config that could send must not stop being able to.
func TestUpdateOnlyRefusesNewProblems(t *testing.T) {
	e := testEnv(t)
	set := func(change func(*config.Config)) error {
		return e.Update(func(c *config.Config) error { change(c); return nil })
	}
	if err := set(func(c *config.Config) { c.Options.FollowUp = true }); err != nil {
		t.Errorf("without a mail account: %v", err)
	}
	if err := set(func(c *config.Config) { c.Options.SendMode = "manual" }); err != nil {
		t.Errorf("by hand: %v", err)
	}
	if err := set(func(c *config.Config) { c.Options.SendMode = "" }); refusal(err) != Invalid {
		t.Errorf("sending without an account: %v", err)
	}
}

func TestUpdateReloadsTheBrokerList(t *testing.T) {
	e := testEnv(t)
	e, err := Load(e.ConfigPath, "", e.Store, e.By)
	if err != nil {
		t.Fatal(err)
	}
	full := e.Brokers
	if err := e.Update(func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil || e.Brokers != full {
		t.Errorf("the list was read again for another setting: %v", err)
	}
	if err := e.Update(func(c *config.Config) error { c.Options.BrokerList = "verified"; return nil }); err != nil {
		t.Fatal(err)
	}
	if n := len(e.Brokers.Brokers); n == 0 || n >= len(full.Brokers) {
		t.Errorf("%d brokers of %d", n, len(full.Brokers))
	}
}

func TestUpdateWhileLocked(t *testing.T) {
	e := testEnv(t)
	t.Cleanup(func() { config.SetPassphrase("") })
	if err := e.Update(func(c *config.Config) error {
		c.Inbox.Password = "made-up"
		return c.SetPassphraseProtection("a made-up passphrase")
	}); err != nil {
		t.Fatal(err)
	}
	config.SetPassphrase("")
	if err := e.Update(func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil {
		t.Errorf("a setting that needs no password: %v", err)
	}
	if err := e.Update(func(c *config.Config) error { c.Inbox.Password = "another"; return nil }); refusal(err) != Locked {
		t.Errorf("a new password: %v", err)
	}
	if _, err := config.Reveal(e.Cfg.Inbox.Password); refusal(AsRefusal(err)) != Locked {
		t.Errorf("reading the password: %v", err)
	}
	plain := errors.New("x")
	if AsRefusal(nil) != nil || AsRefusal(plain) != plain {
		t.Error("another error must stay as it is")
	}
}

func TestRunNow(t *testing.T) {
	e := testEnv(t)
	if err := e.RunNow(); refusal(err) != Blocked {
		t.Errorf("without a way to run: %v", err)
	}
	started := false
	e.StartRun = func() bool { started = !started; return started }
	if err := e.RunNow(); err != nil {
		t.Error(err)
	}
	if err := e.RunNow(); refusal(err) != Busy {
		t.Errorf("while one is running: %v", err)
	}
}

func TestLettersBlockAndLimits(t *testing.T) {
	cfg := testEnv(t).Cfg
	p := cfg.GetProfiles()[0]
	p.Country = ""
	if got := LettersBlock(cfg, p); got != "country" {
		t.Errorf("no country: %q", got)
	}
	p.Country = "DE"
	if got := LettersBlock(cfg, p); got != "email" {
		t.Errorf("no account: %q", got)
	}
	cfg.Options.SendMode = "manual"
	if got := LettersBlock(cfg, p); got != "manual" {
		t.Errorf("by hand: %q", got)
	}
	cfg.Options.DailySendLimit = 3
	if EffectiveDailyLimit(cfg) != 3 || EffectiveDailyLimit(nil) != config.DefaultDailySendLimit {
		t.Error("daily limit")
	}
	if CanWrite(BrokerWithStatus{Broker: broker.Broker{Email: " "}}) || Written(BrokerWithStatus{Status: "failed"}) || !Written(BrokerWithStatus{Status: "unconfirmed"}) {
		t.Error("CanWrite or Written")
	}
	if !strings.HasPrefix(SendGateID("a"), "first-send-") {
		t.Error("the ID is saved in configs, so it can't change")
	}
}

// Each problem counts for itself, whoever's it is and whatever comes first.
func TestChangeComparesEveryProblem(t *testing.T) {
	person := func(id, name, email string) config.NamedProfile {
		return config.NamedProfile{ID: id, Profile: config.Profile{FirstName: name, LastName: "Person", Email: email}}
	}
	good := config.EmailConfig{From: "a@example.com", SMTP: config.SMTPConfig{Host: "mail.example", Port: 587}}
	badMail := person("c", "Cy", "c@example.com")
	badMail.Mail = &config.MailConfig{Email: &config.EmailConfig{SMTP: config.SMTPConfig{Host: "mail.example", Port: 587}}}
	a, b := person("a", "Ann", "a@example.com"), person("b", "Bo", "b@example.com")
	noA, noB, blankA := person("a", "", "a@example.com"), person("b", "", "b@example.com"), person("a", "", "")
	for _, c := range []struct {
		name        string
		before      []config.NamedProfile
		beforeEmail config.EmailConfig
		change      func(*config.Config)
		ok          bool
	}{
		{"fix a while b is broken", []config.NamedProfile{noA, noB}, good, func(c *config.Config) { c.Profiles[0] = a }, true},
		{"fix b while a is broken", []config.NamedProfile{noA, noB}, good, func(c *config.Config) { c.Profiles[1] = b }, true},
		{"break b while a is broken", []config.NamedProfile{noA, b}, good, func(c *config.Config) { c.Profiles[1] = noB }, false},
		{"fix one of two problems", []config.NamedProfile{blankA}, good, func(c *config.Config) { c.Profiles[0].FirstName = "Ann" }, true},
		{"add a second problem", []config.NamedProfile{noA}, good, func(c *config.Config) { c.Profiles[0].Email = "" }, false},
		{"lose the account while a is broken", []config.NamedProfile{noA}, good, func(c *config.Config) { c.Email = config.EmailConfig{} }, false},
		{"lose the account while another one is broken", []config.NamedProfile{a, badMail}, good, func(c *config.Config) { c.Email = config.EmailConfig{} }, false},
		{"break one's own account while the shared one is missing", []config.NamedProfile{a, b}, config.EmailConfig{}, func(c *config.Config) { c.Profiles[1].Mail = badMail.Mail }, false},
		{"reuse an ID while a is broken", []config.NamedProfile{noA, b}, good, func(c *config.Config) { c.Profiles = append(c.Profiles, b) }, false},
		{"an unknown letter", []config.NamedProfile{a}, good, func(c *config.Config) { c.Options.Template = "nope" }, false},
		{"another setting with everything broken", []config.NamedProfile{noA, noB, badMail}, config.EmailConfig{}, func(c *config.Config) { c.Options.FollowUp = true }, true},
	} {
		cfg := &config.Config{Profiles: c.before, Email: c.beforeEmail}
		_, err := Change(cfg, func(next *config.Config) error { c.change(next); return nil })
		if c.ok != (err == nil) || !c.ok && refusal(err) != Invalid {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	old := &config.Config{Profiles: []config.NamedProfile{a}, Options: config.Options{Template: "nope"}}
	if _, err := Change(old, func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil {
		t.Errorf("a letter name that was already wrong: %v", err)
	}
}
