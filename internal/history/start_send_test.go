// Copyright the Outis contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T, s *Store, broker string, age time.Duration) {
	t.Helper()
	if err := s.StartSend(rec(broker, "", time.Now().Add(-age))); err != nil {
		t.Fatal(err)
	}
}

func reopen(t *testing.T, s *Store) *Store {
	t.Helper()
	_ = s.Close()
	s2, err := NewStore(filepath.Join(filepath.Dir(s.journalPath), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	return s2
}

func TestYoungStartIsLeftAloneOnReopen(t *testing.T) {
	s := newTestStore(t)
	start(t, s, "young", time.Minute)
	start(t, s, "stale", 11*time.Minute)
	if err := s.JournalUnrecordedSend(rec("sent", "<1@x>", time.Now())); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s) // rewrites the file for the other two
	s = reopen(t, s)
	if n := countRows(t, s, "young"); n != 0 {
		t.Errorf("young start became %d rows", n)
	}
	if _, ok := s.UnrecordedSendSince("broker", "alice", "young"); !ok {
		t.Error("young start lost in the rewrite")
	}
	if err := s.StartSend(rec("young", "", time.Now())); !errors.Is(err, ErrMayHaveGone) {
		t.Errorf("second start = %v, want ErrMayHaveGone", err)
	}
	for broker, want := range map[string]Status{"stale": StatusUnconfirmed, "sent": StatusSent} {
		if st, err := s.GetBrokerStatus("alice", broker); err != nil || st.Status != want || countRows(t, s, broker) != 1 {
			t.Errorf("%s: %+v, %v; want one %s row", broker, st, err, want)
		}
	}
	if n, _ := s.CountSentSinceProfiles([]string{"alice"}, time.Now().Add(-time.Hour)); n != 3 {
		t.Errorf("counted %d toward the daily limit, want 3", n)
	}
}

// A web app that stays open never replays the journal, so the readers settle a
// stale start themselves, and still report it that one time.
func TestStaleStartSettlesWithoutReopen(t *testing.T) {
	for name, read := range map[string]func(*Store) bool{
		"one":   func(s *Store) bool { _, ok := s.UnrecordedSendSince("broker", "alice", "acme"); return ok },
		"all":   func(s *Store) bool { return !s.UnrecordedSendsSince("broker", "alice")["acme"].IsZero() },
		"start": func(s *Store) bool { return errors.Is(s.StartSend(rec("acme", "", time.Now())), ErrMayHaveGone) },
		"count": func(s *Store) bool {
			n, err := s.CountSentSinceProfiles([]string{"alice"}, time.Now().Add(-time.Hour))
			return err == nil && n == 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			start(t, s, "acme", 11*time.Minute)
			if !read(s) {
				t.Fatal("stale start not seen as possibly sent")
			}
			if st, _ := s.GetBrokerStatus("alice", "acme"); st.Status != StatusUnconfirmed {
				t.Fatalf("status = %q, want unconfirmed", st.Status)
			}
			if _, err := os.Stat(s.journalPath); !os.IsNotExist(err) {
				t.Errorf("settled start still in the journal: %v", err)
			}
			// a caller that chose its companies before the row existed
			if err := s.StartSend(rec("acme", "", time.Now())); !errors.Is(err, ErrMayHaveGone) {
				t.Errorf("start after settling = %v", err)
			}
			if n, _ := s.CountSentSinceProfiles([]string{"alice"}, time.Now().Add(-time.Hour)); n != 1 {
				t.Errorf("counted %d, want 1", n)
			}
			// the person looked and it was not in Sent
			if _, err := s.MarkFailed("alice", "acme", "not in Sent"); err != nil {
				t.Fatal(err)
			}
			if err := s.StartSend(rec("acme", "", time.Now())); err != nil {
				t.Errorf("start after mark failed: %v", err)
			}
		})
	}
}

func TestStoredRowEndsTheStart(t *testing.T) {
	s := newTestStore(t)
	start(t, s, "other", time.Minute)
	start(t, s, "acme", time.Second)
	raw, err := os.ReadFile(s.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(rec("acme", "<1@x>", time.Now())); err != nil {
		t.Fatal(err)
	}
	if got := s.readUnrecorded(); len(got) != 1 || got[0].TargetID != "other" {
		t.Errorf("left = %+v, want only other", got)
	}
	// stopped between storing the row and ending the start
	if err := os.WriteFile(s.journalPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountSentSinceProfiles([]string{"alice"}, time.Now().Add(-time.Hour)); n != 2 {
		t.Errorf("counted %d, want 2", n)
	}
	if n := countRows(t, s, "acme"); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

func TestEndSendAllowsARetry(t *testing.T) {
	s := newTestStore(t)
	r := rec("acme", "", time.Now())
	start(t, s, "acme", 0)
	if err := s.EndSend(r); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.UnrecordedSendSince("broker", "alice", "acme"); ok {
		t.Error("ended send still blocks")
	}
	if err := s.StartSend(r); err != nil {
		t.Errorf("retry: %v", err)
	}
}

// The mail server said yes but the row could not be stored: one sent row, not
// a second unconfirmed one for the start.
func TestJournaledSendReplacesItsStart(t *testing.T) {
	s := newTestStore(t)
	start(t, s, "acme", 20*time.Minute)
	if err := s.JournalUnrecordedSend(rec("acme", "<1@x>", time.Now().Add(-19*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountSentSinceProfiles([]string{"alice"}, time.Now().Add(-time.Hour)); n != 1 {
		t.Errorf("counted %d, want 1", n)
	}
	s = reopen(t, s)
	if st, _ := s.GetBrokerStatus("alice", "acme"); st.Status != StatusSent || countRows(t, s, "acme") != 1 {
		t.Errorf("status %q, %d rows", st.Status, countRows(t, s, "acme"))
	}
}

func TestStartSendFailsWhenItCannotBeWritten(t *testing.T) {
	s := newTestStore(t)
	if err := os.MkdirAll(s.journalPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.StartSend(rec("acme", "", time.Now())); err == nil || errors.Is(err, ErrMayHaveGone) {
		t.Errorf("err = %v, want a write failure", err)
	}
}

// Versions before StartSend drop a line with no target; with one they would
// store it as sent.
func TestOldVersionsIgnoreAStart(t *testing.T) {
	s := newTestStore(t)
	start(t, s, "acme", 0)
	raw, err := os.ReadFile(s.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &old); err != nil || old.Target != "" {
		t.Errorf("target = %q, %v; an old version would replay it", old.Target, err)
	}
}
