// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

// A broker is due when its wait is over: 31 days without an answer, 180 once it
// confirmed or holds nothing (or options.resend_after_days), at once after a failure.
func TestEligibleBrokers(t *testing.T) {
	store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	var brokers []broker.Broker
	for _, s := range []struct {
		id       string
		status   history.Status
		pipeline history.PipelineStatus
		days     int
	}{
		{"never", "", "", 0},
		{"failed", history.StatusFailed, "", 1},
		{"confirmed", history.StatusSent, history.PipelineConfirmed, 100},
		{"nodata", history.StatusSent, history.PipelineNoData, 200},
		{"waiting", history.StatusSent, history.PipelineAwaitingResponse, 26},
		{"waiting-old", history.StatusSent, history.PipelineAwaitingResponse, 32},
	} {
		brokers = append(brokers, broker.Broker{ID: s.id, Email: s.id + "@example.com"})
		if s.status == "" {
			continue
		}
		if err := store.Add(&history.Record{ProfileID: "default", BrokerID: s.id, Status: s.status, SentAt: time.Now().AddDate(0, 0, -s.days)}); err != nil {
			t.Fatal(err)
		}
		if s.pipeline != "" {
			if err := store.OverridePipelineStatus("default", s.id, s.pipeline); err != nil {
				t.Fatal(err)
			}
		}
	}
	for recheck, want := range map[time.Duration]string{0: "failed,never,nodata,waiting-old", 90 * 24 * time.Hour: "confirmed,failed,never,nodata,waiting-old"} {
		got, err := eligibleBrokers(store, config.NamedProfile{ID: "default"}, brokers, recheck)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, b := range got {
			ids = append(ids, b.ID)
		}
		slices.Sort(ids)
		if strings.Join(ids, ",") != want {
			t.Errorf("recheck %v: %v, want %s", recheck, ids, want)
		}
	}
}

// A history database that fails must stop a send, not let it run unchecked
// against the daily cap or the resend cooldown.
func TestSendStepsStopWhenHistoryFails(t *testing.T) {
	store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	profile := config.NamedProfile{ID: "default"}
	list := []broker.Broker{{ID: "a", Email: "a@example.com"}}

	if _, err := eligibleBrokers(store, profile, list, 0); err == nil {
		t.Error("eligibleBrokers ignored a failing history store")
	}
	cfg := &config.Config{Options: config.Options{DailySendLimit: 10}}
	if _, err := applyDailyCap(store, cfg, profile, list, 5); err == nil {
		t.Error("applyDailyCap ignored a failing history store")
	}
}

func TestAutoShare(t *testing.T) {
	separate := config.EmailConfig{SMTP: config.SMTPConfig{Host: "smtp.example.com", Username: "other"}}
	cfg := config.Config{
		Email: config.EmailConfig{SMTP: config.SMTPConfig{Host: "smtp.example.com", Username: "shared"}},
		Profiles: []config.NamedProfile{
			{ID: "alice"},
			{ID: "bob"},
			{ID: "carol", Mail: &config.MailConfig{Email: &separate}},
		},
	}
	for _, tc := range []struct {
		name    string
		profile config.NamedProfile
		limit   int
		want    int
	}{
		{"shared mailbox", cfg.Profiles[0], 50, 25},
		{"limit below profile count", cfg.Profiles[1], 1, 1},
		{"separate mailbox", cfg.Profiles[2], 50, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.Options.DailySendLimit = tc.limit
			if got := autoShare(&cfg, tc.profile); got != tc.want {
				t.Errorf("autoShare(%s) = %d, want %d", tc.profile.ID, got, tc.want)
			}
		})
	}
}

func TestApplyDailyCap(t *testing.T) {
	store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	profile := config.NamedProfile{ID: "default"}
	cfg := &config.Config{Options: config.Options{DailySendLimit: 50}}
	brokers := make([]broker.Broker, 30)
	for i := range brokers {
		brokers[i] = broker.Broker{ID: fmt.Sprintf("b%d", i), Email: fmt.Sprintf("b%d@example.com", i)}
	}

	got, err := applyDailyCap(store, cfg, profile, brokers, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 25 {
		t.Fatalf("auto budget returned %d brokers, want 25", len(got))
	}

	for i := 0; i < 40; i++ {
		if err := store.Add(&history.Record{ProfileID: profile.ID, BrokerID: fmt.Sprintf("old%d", i), Status: history.StatusSent, SentAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	got, err = applyDailyCap(store, cfg, profile, brokers, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("rolling cap returned %d brokers, want 10", len(got))
	}
}

// sendingEnv is an install whose cycles send through rl.
func sendingEnv(t *testing.T, rl *smtptest.Relay, options string) *cliEnv {
	t.Helper()
	return newCLIEnv(t, relayConfig(rl, options+sendingCycles))
}

func stats(t *testing.T, e *cliEnv, profile string) (total, sent, failed int) {
	t.Helper()
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	total, sent, failed, _ = store.GetStats(profile)
	return
}

func TestCycleRetriesOnlyWhatFailed(t *testing.T) {
	rl := smtptest.Start(t)
	e := sendingEnv(t, rl, "")
	rl.Reject("dpo@globex.example", true)
	mustContain(t, e.cycle(t), "Sent successfully", "Failed:", "Complete: 1 sent, 1 failed")
	rl.Reject("dpo@globex.example", false)
	mustContain(t, e.cycle(t), "Complete: 1 sent, 0 failed")
	if got := rl.Recipients(); !slices.Equal(got, []string{"privacy@acme.example", "dpo@globex.example"}) {
		t.Errorf("relay got %v", got)
	}
	if _, sent, failed := stats(t, e, "default"); sent != 2 || failed != 1 {
		t.Errorf("history sent/failed = %d/%d", sent, failed)
	}
}

// options that keep a letter from going out, and what is said about it
func TestCycleScope(t *testing.T) {
	for name, tc := range map[string]struct {
		options, brokers string
		want             []string
		says             string
	}{
		"regions":         {"  regions: [eu]\n", "", []string{"privacy@acme.example"}, ""},
		"global counts":   {"  regions: [eu]\n", strings.Replace(testBrokersYAML, "region: us", "region: global", 1), []string{"privacy@acme.example", "dpo@globex.example"}, ""},
		"other countries": {"", strings.Replace(testBrokersYAML, "    region: eu\n", "    region: eu\n    countries: [DE]\n", 1), []string{"dpo@globex.example"}, "Skipping 1 broker(s) that only handle other countries than \"Latvia\""},
		"excluded":        {"  excluded_brokers: [acme]\n", "", []string{"dpo@globex.example"}, ""},
		"AI off":          {"  excluded_brokers: [acme]\n", strings.Replace(testBrokersYAML, "category: people-search", "category: ai-provider", 1), nil, ""},
		"AI on":           {"  excluded_brokers: [acme]\n  ai_providers: true\n", strings.Replace(testBrokersYAML, "category: people-search", "category: ai-provider", 1), []string{"dpo@globex.example"}, ""},
		"dry run":         {"  dry_run: true\n", "", nil, "options.dry_run is on"},
		"daily limit":     {"  daily_send_limit: 1\n", "", []string{"privacy@acme.example"}, "Up to 1 emails now"},
	} {
		t.Run(name, func(t *testing.T) {
			rl := smtptest.Start(t)
			e := sendingEnv(t, rl, tc.options)
			if tc.brokers != "" {
				if err := os.WriteFile(e.brokersPath, []byte(tc.brokers), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out := e.cycle(t)
			if got := rl.Recipients(); !slices.Equal(got, tc.want) {
				t.Errorf("wrote to %v, want %v\n%s", got, tc.want, out)
			}
			mustContain(t, out, tc.says)
		})
	}
}

// A lost final reply reads as "may have been sent", and is not sent again.
func TestCycleShowsUnconfirmedSends(t *testing.T) {
	rl := smtptest.Start(t)
	rl.AfterData("")
	e := sendingEnv(t, rl, "  excluded_brokers: [globex]\n")
	mustContain(t, e.cycle(t), "May have been sent: no reply", "0 sent, 0 failed, 1 may have been sent")
	mustContain(t, e.cycle(t), "Nothing to send")
}

func TestCycleRefusesBadSettings(t *testing.T) {
	rl := smtptest.Start(t)
	bad := strings.Replace(relayConfig(rl, ""), "template: gdpr", "template: custom", 1) + "  custom_template: |\n    Dear {{.Nope\n" + sendingCycles
	for want, cfg := range map[string]string{
		"custom template":     bad,
		"invalid broker list": relayConfig(rl, "  broker_list: partial\n"+sendingCycles),
	} {
		if _, err := newCLIEnv(t, cfg).run(t, "", "auto", "--once"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	if len(rl.Recipients()) != 0 {
		t.Error("a refused cycle reached the relay")
	}
}

func TestCycleStopsOnRepeatedAuthFailures(t *testing.T) {
	rl := smtptest.Start(t)
	rl.FailAuth()
	e := sendingEnv(t, rl, "")
	var list strings.Builder
	list.WriteString("brokers:\n")
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		list.WriteString("  - {id: " + id + ", name: " + id + ", email: privacy@" + id + ".example, region: eu}\n")
	}
	if err := os.WriteFile(e.brokersPath, []byte(list.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := e.run(t, "", "auto", "--once")
	if err == nil || !strings.Contains(err.Error(), "3 consecutive authentication failures") {
		t.Fatalf("err = %v", err)
	}
	if total, _, _ := stats(t, e, "default"); total != 3 {
		t.Errorf("attempts = %d, want the 4th broker untouched", total)
	}
}

// If a letter can't be noted first, none goes out, and the saved state says so
// for the Settings page.
func TestCycleStopsWhenLettersCannotBeNoted(t *testing.T) {
	rl := smtptest.Start(t)
	e := sendingEnv(t, rl, "")
	dir := filepath.Dir(e.cfgPath)
	if err := os.Mkdir(filepath.Join(dir, "unrecorded-sends.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := e.run(t, "", "auto", "--once")
	if err == nil || !strings.Contains(err.Error(), "could not note the letter before sending it") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, "[2/2]") || len(rl.Recipients()) != 0 {
		t.Errorf("went on to the next company; sent %v\n%s", rl.Recipients(), out)
	}
	st, err := schedule.LoadState(dir)
	if err != nil || st == nil || st.Sent != 0 || !strings.Contains(st.Error, "could not note the letter before sending it") {
		t.Errorf("state = %+v, %v", st, err)
	}
}

// A scan from the web app or Claude doesn't wait for a cycle. A company whose
// answer it stores between two letters gets none, not a whole new request.
func TestCycleLeavesOutWhoAnswersMeanwhile(t *testing.T) {
	rl := smtptest.Start(t)
	held := rl.Hold(t)
	cfg := strings.Replace(relayConfig(rl, "  followup: true\n"+sendingCycles), "port: "+strconv.Itoa(rl.Port), "port: "+strconv.Itoa(held.Port), 1)
	e := newCLIEnv(t, cfg)
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	for i, id := range []string{"acme", "globex"} {
		if err := store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id, Email: "privacy@" + id + ".example", Template: "gdpr", Status: history.StatusSent, SentAt: time.Now().AddDate(0, 0, i-45)}); err != nil {
			t.Fatal(err)
		}
	}
	stored := make(chan error, 1)
	go func() {
		defer held.Release()
		for range 1000 {
			if held.Connections.Load() > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		stored <- store.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: "globex", BrokerName: "Globex", ResponseType: "unknown", EmailSubject: "Your request", EmailBody: "Hello.", ReceivedAt: time.Now()})
	}()
	mustContain(t, e.cycle(t), "[2/2] Globex", "Not written to. It answered", "Complete: 1 sent, 0 failed")
	if err := <-stored; err != nil {
		t.Fatal(err)
	}
	if got := rl.Recipients(); !slices.Equal(got, []string{"privacy@acme.example"}) {
		t.Errorf("wrote to %v", got)
	}
	recs, err := store.LatestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.BrokerID == "acme" && !history.IsFollowUp(r.Template) {
			t.Errorf("acme got %s", r.Template)
		}
	}
}
