// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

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
