// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"errors"
	"testing"
	"time"
)

func accountReq(status string, at time.Time) *AccountRequest {
	return &AccountRequest{ProfileID: "alice", PlatformID: "plat", To: "dpo@plat.example", Subject: "Delete my account",
		Method: AccountMailSMTP, Status: status, SentAt: at}
}

func TestStaleAccountStartBecomesUnconfirmed(t *testing.T) {
	s := newTestStore(t)
	if err := s.StartAccountSend(accountReq("", time.Now().Add(-11*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.UnrecordedSendSince("account", "alice", "plat"); !ok {
		t.Error("stale start not seen as possibly sent")
	}
	reqs, err := s.SentAccountRequests("alice")
	if got := reqs["plat"]; err != nil || got.Status != string(StatusUnconfirmed) || got.Subject != "Delete my account" || got.Error != interruptedText {
		t.Errorf("settled as %+v, %v", got, err)
	}
	if err := s.StartAccountSend(accountReq("", time.Now())); !errors.Is(err, ErrMayHaveGone) {
		t.Errorf("start after settling = %v", err)
	}
	s = reopen(t, s)
	if n, _ := s.CountSentSinceProfiles([]string{"alice"}, time.Now().Add(-time.Hour)); n != 1 {
		t.Errorf("counted %d, want 1", n)
	}
	if n := countRows(t, s, "plat"); n != 0 {
		t.Errorf("%d broker rows for an account email", n)
	}
}

// A company and a service may share an id; one must not block or end the other.
func TestAccountAndBrokerStartsAreSeparate(t *testing.T) {
	s := newTestStore(t)
	start(t, s, "plat", time.Minute)
	if err := s.StartAccountSend(accountReq("", time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAccountRequest(accountReq("failed", time.Now())); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.UnrecordedSendSince("account", "alice", "plat"); ok {
		t.Error("the stored row did not end the account start")
	}
	if _, ok := s.UnrecordedSendSince("broker", "alice", "plat"); !ok {
		t.Error("the account row ended the broker letter's start")
	}
}

func TestLateAccountOutcomeReplacesTheInterruptedRow(t *testing.T) {
	for _, status := range []string{"sent", "failed"} {
		s := newTestStore(t)
		r := accountReq("", time.Now().Add(-11*time.Minute))
		if err := s.StartAccountSend(r); err != nil {
			t.Fatal(err)
		}
		s.UnrecordedSendsSince("account", "alice") // settles it
		r.Status, r.SentAt = status, time.Now()
		if err := s.AddAccountRequest(r); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.queryRow(`SELECT COUNT(*) FROM account_requests`).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: %d rows, %v; want 1", status, n, err)
		}
	}
}
