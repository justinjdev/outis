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
)

const twoBrokers = `brokers:
  - {id: acme, name: Acme Data, email: privacy@acme.example, region: global, category: marketing}
  - {id: beta, name: Beta Data, email: privacy@beta.example, region: global, category: marketing}
`

// testEnv is Load on a made-up person, list and history in a temporary folder.
func testEnv(t *testing.T) *Env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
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
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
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
	if !e.SendGated("default") || !e.AnySendGated() || e.CycleGated() {
		t.Error("a new profile must confirm first, and no cycle sends for it")
	}
	e.Cfg.Options.NoticesSeen = []string{SendGateID("default")}
	if e.SendGated("default") {
		t.Error("still gated after confirming")
	}
	e.Cfg = nil
	if e.SendGated("default") || e.AnySendGated() || e.CycleGated() {
		t.Error("gated without a config")
	}
}

func TestLettersBlockAndLimits(t *testing.T) {
	cfg := testEnv(t).Cfg
	p := cfg.GetProfiles()[0]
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
