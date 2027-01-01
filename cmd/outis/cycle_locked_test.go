// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"path/filepath"
	"strings"
	"testing"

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
