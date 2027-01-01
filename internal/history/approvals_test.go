// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"errors"
	"testing"
	"time"
)

func TestBatchApprovalIsSingleUseAndDigestBound(t *testing.T) {
	s := newTestStore(t)
	if err := s.CreateBatchApproval(BatchApproval{PlanID: "p1", ProfileID: "default", Digest: "d1", Preview: "{}", ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeBatchApproval("default", "p1", "d1"); err == nil {
		t.Fatal("consumed before approval")
	}
	if got, _ := s.PendingBatchApprovals(); len(got) != 1 || got[0].PlanID != "p1" {
		t.Fatalf("pending=%+v", got)
	}
	if err := s.ApproveBatch("p1", "cli"); err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveBatch("p1", "web"); err == nil {
		t.Fatal("approved twice")
	}
	if err := s.ConsumeBatchApproval("default", "p1", "other-digest"); err == nil {
		t.Fatal("consumed with a different digest")
	}
	if err := s.ConsumeBatchApproval("default", "p1", "d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeBatchApproval("default", "p1", "d1"); err == nil {
		t.Fatal("spent approval consumed again")
	}
}

func TestBatchApprovalExpires(t *testing.T) {
	s := newTestStore(t)
	if err := s.CreateBatchApproval(BatchApproval{PlanID: "old", ProfileID: "default", Digest: "d", Preview: "{}", ExpiresAt: time.Now().Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveBatch("old", "web"); err == nil {
		t.Fatal("expired preview approved")
	}
	if got, _ := s.PendingBatchApprovals(); len(got) != 0 {
		t.Fatalf("expired preview listed: %+v", got)
	}
}

func TestApprovedForAndDecline(t *testing.T) {
	s := newTestStore(t)
	add := func(plan, profile, digest string, left time.Duration) {
		t.Helper()
		if err := s.CreateBatchApproval(BatchApproval{PlanID: plan, ProfileID: profile, Digest: digest, Preview: "{}", ExpiresAt: time.Now().Add(left)}); err != nil {
			t.Fatal(err)
		}
	}
	none := func(what, profile, digest string) {
		t.Helper()
		if id, err := s.ApprovedFor(profile, digest); !errors.Is(err, ErrNoPendingApproval) {
			t.Errorf("%s: found %q, %v", what, id, err)
		}
	}
	add("p", "alice", "d", time.Minute)
	none("not approved", "alice", "d")
	if err := s.ApproveBatch("p", "web"); err != nil {
		t.Fatal(err)
	}
	none("another profile", "bob", "d")
	none("another digest", "alice", "other")
	if id, err := s.ApprovedFor("alice", "d"); err != nil || id != "p" {
		t.Fatalf("approved: %q %v", id, err)
	}
	if err := s.ConsumeBatchApproval("alice", "p", "d"); err != nil {
		t.Fatal(err)
	}
	none("spent", "alice", "d")
	if err := s.DeclineBatch("p"); !errors.Is(err, ErrNoPendingApproval) {
		t.Errorf("declined a spent approval: %v", err)
	}

	add("no", "alice", "d2", time.Minute)
	if err := s.DeclineBatch("no"); err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveBatch("no", "web"); err == nil {
		t.Error("approved after a no")
	}
	if got, _ := s.PendingBatchApprovals(); len(got) != 0 {
		t.Errorf("declined but still waiting: %+v", got)
	}

	add("late-no", "alice", "d3", time.Minute)
	if err := s.ApproveBatch("late-no", "web"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeclineBatch("late-no"); err != nil {
		t.Fatal(err)
	}
	none("approved, then declined", "alice", "d3")

	add("old", "alice", "d4", -time.Second)
	if err := s.DeclineBatch("old"); !errors.Is(err, ErrNoPendingApproval) {
		t.Errorf("declined an expired request: %v", err)
	}
}
