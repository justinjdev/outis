// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/imaptest"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

// imapInbox serves INBOX with the given (from, subject, body) messages and
// returns its inbox: YAML.
func imapInbox(t *testing.T, mails ...[3]string) string {
	t.Helper()
	srv := imaptest.StartWith(t, imaptest.Options{Move: false})
	for _, m := range mails {
		srv.DeliverWithHeaders(t, "INBOX", m[0], m[1], m[2], time.Now(), "Authentication-Results: mx.example; dmarc=pass") // vouched for, so replies and bounces are trusted
	}
	return "inbox:\n  enabled: true\n  server: 127.0.0.1\n  port: " + strconv.Itoa(srv.Inbox.Port) + "\n  email: username\n  password: password\n  auth_server_id: mx.example\n"
}

func addSent(t *testing.T, e *cliEnv, profile, brokerID, email string) {
	t.Helper()
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Add(&history.Record{ProfileID: profile, BrokerID: brokerID, BrokerName: brokerID, Email: email,
		Template: "gdpr", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func TestAutoOnce(t *testing.T) {
	rl := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(rl, imapInbox(t, [3]string{"privacy@acme.example", "Re: request", "We deleted your data."})+sendingCycles))
	t.Setenv("XPC_SERVICE_NAME", "")
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("OUTIS_AUTO_MODE", "serve")
	out, err := e.run(t, "", "auto", "--once")
	if err != nil {
		t.Fatalf("auto: %v\n%s", err, out)
	}
	mustContain(t, out, "Outis cycle", "Complete: 2 sent", "emails from data brokers")
	st, err := schedule.LoadState(filepath.Dir(e.cfgPath))
	if err != nil || st == nil || st.Mode != "serve" || st.Sent != 2 || st.Error != "" {
		t.Errorf("state = %+v, %v", st, err)
	}

	// A held lock makes a second cycle skip quietly.
	release, ok, _ := schedule.TryLock(filepath.Dir(e.cfgPath))
	if !ok {
		t.Fatal("lock not free")
	}
	out, _ = e.run(t, "", "auto", "--once")
	release()
	mustContain(t, out, "already running")

	// Manual mode skips sends; a broken config is recorded as the error.
	m := newCLIEnv(t, manualConfig+sendingCycles)
	t.Setenv("OUTIS_AUTO_MODE", "")
	out, _ = m.run(t, "", "auto", "--once")
	mustContain(t, out, "send_mode is manual - skipping sends")
	_ = os.WriteFile(m.cfgPath, []byte("profiles: [oops"), 0o600)
	if _, err := m.run(t, "", "auto", "--once"); err == nil {
		t.Error("broken config cycle succeeded")
	}
	if st, _ := schedule.LoadState(filepath.Dir(m.cfgPath)); st == nil || st.Error == "" || st.Mode != "once" {
		t.Errorf("failure not recorded: %+v", st)
	}

	// the system's scheduler, and the bare command
	t.Setenv("INVOCATION_ID", "systemd")
	_ = e.cycle(t)
	if st, _ := schedule.LoadState(filepath.Dir(e.cfgPath)); st == nil || st.Mode != "os" {
		t.Errorf("under the OS job: %+v", st)
	}
	if _, err := e.run(t, "", "auto"); err != nil {
		t.Errorf("auto without --once: %v", err)
	}
}

// Each reply is stored once, by whichever cycle finds it first.
func TestCycleReadsRepliesOnce(t *testing.T) {
	rl := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(rl, imapInbox(t,
		[3]string{"privacy@acme.example", "Re: Erasure request", "We have deleted your personal data from our systems."},
		[3]string{"dpo@globex.example", "Your request", "Please complete our opt-out form at https://globex.example/optout"},
	)))
	addSent(t, e, "default", "acme", "privacy@acme.example")
	mustContain(t, e.cycle(t), "Found 2 emails from data brokers", "2 new", "Acme Data: success", "Globex: form_required")
	mustContain(t, e.cycle(t), "Found 2 emails from data brokers", "0 new")
}

func TestRotateLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auto.log")
	_ = os.WriteFile(path, make([]byte, maxAutoLog+1), 0o600)
	rotateLog(path)
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Error("oversized log not rotated")
	}
	_ = os.WriteFile(path, []byte("small"), 0o600)
	rotateLog(path)
	if _, err := os.Stat(path); err != nil {
		t.Error("small log moved")
	}
}

// blockHistory puts a directory where history.db goes, so opening it fails.
func blockHistory(t *testing.T, e *cliEnv) {
	t.Helper()
	if err := os.Mkdir(history.DBPathFor(e.cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestAutoCycleFailures(t *testing.T) {
	rl := smtptest.Start(t)

	blocker := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blocker, nil, 0o600)
	if _, err := runCLI(t, "", "--config", filepath.Join(blocker, "config.yaml"), "auto", "--once"); err == nil {
		t.Error("config dir under a file accepted")
	}

	e := newCLIEnv(t, relayConfig(rl, ""))
	dir := filepath.Dir(e.cfgPath)
	_ = os.Mkdir(filepath.Join(dir, "auto.lock"), 0o700)
	if _, err := e.run(t, "", "auto", "--once"); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Errorf("unopenable lock: %v", err)
	}

	e = newCLIEnv(t, relayConfig(rl, "inbox:\n  enabled: true\n  server: 127.0.0.1\n  port: 1\n  email: a@b.example\n  password: p\n"))
	_ = os.Mkdir(filepath.Join(filepath.Dir(e.cfgPath), "auto-state.json.tmp"), 0o700)
	if _, err := e.run(t, "", "auto", "--once"); err == nil || !strings.Contains(err.Error(), "inbox") {
		t.Errorf("unreachable inbox in a cycle: %v", err)
	}

	noSend := newCLIEnv(t, "profiles:\n  - id: default\n    first_name: A\n    last_name: B\n    email: a@b.example\n"+sendingCycles)
	if _, err := noSend.run(t, "", "auto", "--once"); err == nil || !strings.Contains(err.Error(), "send (default)") {
		t.Errorf("invalid send config in a cycle: %v", err)
	}
	if sentSince(filepath.Join(t.TempDir(), "missing.yaml"), time.Now()) != 0 {
		t.Error("sentSince without a config")
	}
	fresh := newCLIEnv(t, manualConfig)
	blockHistory(t, fresh)
	if sentSince(fresh.cfgPath, time.Now()) != 0 {
		t.Error("sentSince without a history")
	}
}

// The state file's per-cycle count covers every profile once, even when they share a mailbox.
func TestSentSinceCountsEachSendOnce(t *testing.T) {
	e := newCLIEnv(t, `profiles:
  - id: alice
    first_name: A
    last_name: B
    email: a@b.example
  - id: bob
    first_name: C
    last_name: D
    email: c@d.example
email:
  from: a@b.example
  smtp: {host: smtp.example, port: 587, username: u, password: p}
`)
	addSent(t, e, "alice", "acme", "p@acme.example")
	addSent(t, e, "bob", "acme", "p@acme.example")
	if n := sentSince(e.cfgPath, time.Now().Add(-time.Hour)); n != 2 {
		t.Errorf("sentSince = %d, want 2", n)
	}
}

// Automation can be on for someone added later, who never confirmed what
// sending does. The cycle itself must not write for them.
func TestCycleWaitsForTheFirstConfirmation(t *testing.T) {
	rl := smtptest.Start(t)
	e := newCLIEnv(t, strings.Replace(relayConfig(rl, sendingCycles), "first-send-default", "other", 1))
	out, err := e.run(t, "", "auto", "--once")
	if err == nil || !strings.Contains(err.Error(), "Before your first send") {
		t.Errorf("err = %v\n%s", err, out)
	}
	if n := len(rl.Data()); n != 0 {
		t.Errorf("%d letters sent", n)
	}
}
