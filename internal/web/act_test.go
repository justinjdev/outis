// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/justinjdev/outis/internal/testenv"
)

func (s *Server) sendGated(cfg *config.Config, profileID string) bool {
	return s.sendRefusal(cfg, profileID) != ""
}

// startJob starts a job for a profile that has none running.
func startJob(s *Server, total int, profileID string) *Job {
	job, created := s.jobManager.CreateIfNoActive(total, profileID)
	if !created {
		panic("profile " + profileID + " already has a job")
	}
	return job
}

// A change through the shared steps must reach the running server, its letters
// included, and keep what another process saved in between.
func TestActUpdateReachesTheServer(t *testing.T) {
	s := newTestServer(t, testConfig())
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(s.configPath, s.getConfig()); err != nil {
		t.Fatal(err)
	}
	s.refreshConfig() // adopts the file
	before := s.getConfig()
	if err := config.Update(s.configPath, func(c *config.Config) error { c.Options.DailySendLimit = 7; return nil }); err != nil {
		t.Fatal(err)
	}

	e := s.act()
	if err := e.Update(func(c *config.Config) error { c.Options.MinimalDetails = true; return nil }); err != nil {
		t.Fatal(err)
	}
	cfg := s.getConfig()
	if !cfg.Options.MinimalDetails || cfg.Options.DailySendLimit != 7 || e.Cfg != cfg || before.Options.MinimalDetails {
		t.Errorf("after the update: %+v", cfg.Options)
	}
	if got := s.tmplEngine.DetailsFor(cfg.GetProfiles()[0].Profile, broker.Broker{ID: "acme"}); got != history.DetailsMinimal {
		t.Errorf("the letters still use the old options: %v", got)
	}
	if stamp := fileStamp(s.configPath); stamp != s.cfgStamp {
		t.Error("the server takes its own save for an outside edit")
	}

	no := errors.New("no")
	if err := e.Update(func(c *config.Config) error { c.Options.DailySendLimit = 99; return no }); !errors.Is(err, no) || s.getConfig() != cfg {
		t.Errorf("a refused change was kept: %v", err)
	}
	s.configPath = unwritableConfigPath(t)
	if s.act().Update(func(c *config.Config) error { c.Options.DailySendLimit = 99; return nil }) == nil || s.getConfig() != cfg {
		t.Error("a change that was not saved is in use")
	}
}

func TestHoldRefusesWhileThisServerSends(t *testing.T) {
	s := newTestServer(t, testConfig())
	refused := func() bool {
		t.Helper()
		_, err := s.act().Hold("default")
		var r actions.Refusal
		_, ok := s.holdMail("default")
		if ok != (err == nil) || err != nil && (!errors.As(err, &r) || r.Kind != actions.Busy) {
			t.Fatalf("holdMail = %v, Hold = %v", ok, err)
		}
		return err != nil
	}
	job := startJob(s, 1, "default")
	if !refused() {
		t.Error("held during a send job")
	}
	job.Complete()
	s.cycleRunning = true
	if !refused() {
		t.Error("held during a cycle")
	}
	s.cycleRunning = false

	// both ways in, many at once: one gets it and nothing locks up
	var wg sync.WaitGroup
	got := make(chan func(), 20)
	for i := range 20 {
		wg.Go(func() {
			if i%2 == 0 {
				if release, ok := s.holdMail("default"); ok {
					got <- release
				}
			} else if release, err := s.act().Hold("default"); err == nil {
				got <- release
			}
		})
	}
	wg.Wait()
	if len(got) != 1 {
		t.Errorf("%d held the mailbox at once", len(got))
	}
	close(got)
	for release := range got {
		release()
	}
}

// The pages still list the brokers when the history can't be read.
func TestPagesListBrokersWithoutHistory(t *testing.T) {
	s := smokeServer(t)
	want := len(s.brokers().Brokers)
	_ = s.historyStore.Close()
	all := brokerQuery{AllCountries: true, AnyRegion: true, ShowExcluded: true}
	if _, err := s.act().BrokersFor("default", all); err == nil {
		t.Error("the shared step hid the error")
	}
	rows := s.listBrokers("default", all)
	if len(rows) != want || rows[0].Status != "never" {
		t.Errorf("%d of %d brokers listed", len(rows), want)
	}
	if st := s.getStats("default"); st.TotalBrokers == 0 || st.Pending != st.TotalBrokers {
		t.Errorf("stats = %+v", st)
	}
}

func refusedAs(err error, kind actions.RefusalKind) bool {
	var r actions.Refusal
	return errors.As(err, &r) && r.Kind == kind
}

func TestActUpdateFillsDefaultsAndReloadsTheList(t *testing.T) {
	testenv.SetHome(t, t.TempDir()) // no stray ~/.outis/brokers.local.yaml
	s := newTestServer(t, nil)
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	s.cfgStamp = "none"
	if err := s.act().Update(func(c *config.Config) error { c.Profiles = testConfig().Profiles; return nil }); err != nil {
		t.Fatal(err)
	}
	if o := s.getConfig().Options; o.Template == "" || o.RateLimitMs == 0 || o.DailySendLimit == 0 {
		t.Errorf("after the first save: %+v", o)
	}
	mine := s.brokers()
	e := s.act()
	if err := e.Update(func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil || s.brokers() != mine {
		t.Errorf("the list was read again for another setting: %v", err)
	}
	if err := e.Update(func(c *config.Config) error { c.Options.BrokerList = "verified"; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(s.brokers().Brokers) == 0 || e.Brokers != s.brokers() {
		t.Errorf("%d brokers in the server, %d in the env", len(s.brokers().Brokers), len(e.Brokers.Brokers))
	}
	s.refreshConfig()
	if s.getConfig() != e.Cfg {
		t.Error("the server takes its own save for an outside edit")
	}
}

func TestActUpdateRefuses(t *testing.T) {
	s := smokeServer(t)
	s.refreshConfig()
	cfg := s.getConfig()
	set := func(change func(*config.Config)) error {
		return s.act().Update(func(c *config.Config) error { change(c); return nil })
	}
	if err := set(func(c *config.Config) { c.Options.CustomTemplate = "{{.Nope" }); !refusedAs(err, actions.Invalid) || s.getConfig() != cfg {
		t.Errorf("a broken letter: %v", err)
	}

	// a file the server could not read, and already knows about
	broken := []byte("options: [")
	if err := os.WriteFile(s.configPath, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	s.refreshConfig()
	err := set(func(c *config.Config) { c.Options.FollowUp = true })
	if got, _ := os.ReadFile(s.configPath); err == nil || string(got) != string(broken) || s.getConfig() != cfg {
		t.Errorf("a broken file was overwritten: %v", err)
	}
}

func TestActUpdateNeedsTheConfigLock(t *testing.T) {
	s := smokeServer(t)
	// a folder in its place can't be locked, which saves waiting out the timeout
	if err := os.Mkdir(strings.TrimSuffix(s.configPath, ".yaml")+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := s.getConfig()
	called := false
	if err := s.act().Update(func(*config.Config) error { called = true; return nil }); err == nil || called || s.getConfig() != cfg {
		t.Errorf("saved without the lock: %v", err)
	}
}

// A copy restored with its old time and size looks like the broken file the
// server saw before.
func TestActUpdateSeesAFileThatIsReadableAgain(t *testing.T) {
	s := smokeServer(t)
	s.refreshConfig()
	if err := config.Update(s.configPath, func(c *config.Config) error { c.Options.DailySendLimit = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	edited, err := os.ReadFile(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(2 * time.Second)
	write := func(b []byte) {
		t.Helper()
		if err := errors.Join(os.WriteFile(s.configPath, b, 0o600), os.Chtimes(s.configPath, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte("[" + string(edited[1:])))
	s.refreshConfig()
	write(edited)
	if err := s.act().Update(func(c *config.Config) error { c.Options.FollowUp = true; return nil }); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Options.DailySendLimit; got != 7 || !saved.Options.FollowUp {
		t.Errorf("the edit was lost: daily limit %d", got)
	}
}

// An unread history must not let a send through, and the message must not send
// the person to a card that isn't there.
func TestUnreadableHistoryStopsSending(t *testing.T) {
	relay := smtptest.Start(t)
	s := gatedServer(t, relay)
	_ = s.historyStore.Close()
	p := s.getConfig().GetProfiles()[0]
	if s.sendGateFor(s.getConfig(), p) != nil {
		t.Error("the card would let the person confirm past it")
	}
	setOptions(s, func(c *config.Config) { c.Schedule.AllBrokers = []string{p.ID} })
	for target, form := range map[string]url.Values{
		"/api/send-all": nil, "/api/send/spokeo": nil,
		"/settings/automation": {"action": {"run"}},
	} {
		body := post(t, s, target, form).Body.String()
		if !strings.Contains(body, "Outis can’t read its history") || strings.Contains(body, "Confirm “Before") {
			t.Errorf("%s: %.300s", target, body)
		}
	}
	setOptions(s, func(c *config.Config) { c.Schedule.AllBrokers = nil })
	body := post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"6"}, "automation_task": {"send"}}).Body.String()
	if !strings.Contains(body, "Outis can’t read its history") || s.getConfig().Schedule.SendRequests {
		t.Error("automation was set to send")
	}
	if len(relay.Recipients()) != 0 {
		t.Error("something was sent")
	}
}

func TestActRunNow(t *testing.T) {
	s := newTestServer(t, testConfig())
	startJob(s, 1, "default")
	if err := s.act().RunNow(); !refusedAs(err, actions.Busy) {
		t.Errorf("during a send: %v", err)
	}
}
