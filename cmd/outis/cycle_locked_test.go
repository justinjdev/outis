// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

func rowsIn(t *testing.T, e *cliEnv) int {
	t.Helper()
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.GetAllRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// An automatic run nobody gave the passphrase stops before the first letter and
// says why, instead of noting every company as failed.
func TestLockedCycleStopsBeforeTheFirstLetter(t *testing.T) {
	relay := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(relay, sendingCycles))
	protect(t, e, relay, "made-up passphrase", "made-up-password")
	t.Setenv("XPC_SERVICE_NAME", "")
	t.Setenv("INVOCATION_ID", "")
	last := func() string {
		t.Helper()
		st, err := schedule.LoadState(filepath.Dir(e.cfgPath))
		if err != nil || st == nil {
			t.Fatalf("no state: %v", err)
		}
		return st.Error
	}

	if _, err := e.run(t, "", "auto", "--once"); err == nil || last() != config.ErrLocked.Error() {
		t.Errorf("locked: %v, last error %q", err, last())
	}
	t.Setenv("INVOCATION_ID", "made-up") // as systemd starts it
	if _, err := e.run(t, "", "auto", "--once"); err == nil || !strings.Contains(last(), config.ErrLocked.Error()) || !strings.Contains(last(), "scheduler can't enter it") {
		t.Errorf("under the OS scheduler: %v, last error %q", err, last())
	}
	t.Setenv("INVOCATION_ID", "")
	// must not read as locked: the web app would hand over the same one for ever
	if _, err := e.run(t, "another one", "auto", "--once", "--passphrase-stdin"); err == nil || strings.Contains(last(), config.ErrLocked.Error()) || !strings.Contains(last(), "does not open") {
		t.Errorf("the wrong passphrase: %v, last error %q", err, last())
	}
	if n := rowsIn(t, e); n != 0 || len(relay.Recipients()) != 0 {
		t.Errorf("%d rows, %d letters", n, len(relay.Recipients()))
	}
	if _, err := e.run(t, "made-up passphrase", "auto", "--once", "--passphrase-stdin"); err != nil || last() != "" || len(relay.Recipients()) != 2 {
		t.Errorf("handed over: %v, last error %q, %d letters", err, last(), len(relay.Recipients()))
	}
}

// A passphrase has nothing to do with a cycle that needs no password.
func TestCycleWithNothingToUnlockIsNotStopped(t *testing.T) {
	relay := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(relay, ""))
	protect(t, e, relay, "made-up passphrase", "made-up-password")
	if out, err := e.run(t, "", "auto", "--once"); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// "Run now" on the page Claude started is the person's: it finishes although
// Claude, and the page with it, closes at once. The passphrase typed there
// reaches the run without being written down.
func TestRunNowOutlivesClaude(t *testing.T) {
	const passphrase, password = "made-up passphrase", "made-up-password"
	relay := smtptest.Start(t)
	e := newCLIEnv(t, "")
	yaml := strings.Replace(relayConfig(relay, "  notices_seen: [first-send-default]\n  broker_file: "+e.brokersPath+"\n"+sendingCycles), "rate_limit_ms: 1\n", "rate_limit_ms: 1500\n", 1)
	if err := os.WriteFile(e.cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	protect(t, e, relay, passphrase, password)

	p := startMCP(t, "--config", e.cfgPath)
	page, _ := p.call(t, "open_page", map[string]any{"page": "unlock"})["structuredContent"].(map[string]any)
	address, _ := page["url"].(string)
	if address == "" {
		t.Fatalf("open_page: %v", page)
	}
	post := func(path string, form url.Values) {
		t.Helper()
		resp, err := http.PostForm(strings.TrimSuffix(address, "/unlock")+path, form)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	post("/unlock", url.Values{"passphrase": {passphrase}})
	post("/settings/automation", url.Values{"action": {"run"}})
	dir := filepath.Dir(e.cfgPath)
	for deadline := time.Now().Add(20 * time.Second); len(relay.Recipients()) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(dir, schedule.LogFile))
			t.Fatalf("nothing was sent: %s", log)
		}
	}
	p.disconnect(t)
	if n := len(relay.Recipients()); n != 1 {
		t.Fatalf("%d letters before Claude closed, so this shows nothing", n)
	}

	var st *schedule.State
	for deadline := time.Now().Add(20 * time.Second); st == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		st, _ = schedule.LoadState(dir)
	}
	if st == nil || st.Mode != "serve" || st.Error != "" || st.Sent != 2 || len(relay.Recipients()) != 2 {
		t.Errorf("state %+v, %d letters", st, len(relay.Recipients()))
	}
	log, err := os.ReadFile(filepath.Join(dir, schedule.LogFile))
	if err != nil || !strings.Contains(string(log), "Complete: 2 sent") || strings.Contains(string(log), passphrase) {
		t.Errorf("log: %v\n%s", err, log)
	}
}
