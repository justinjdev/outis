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

	for digest, want := range map[string]bool{"d": false, "d2": true, "d3": true, "other": false} {
		if got, err := s.DeclinedSince("alice", digest, time.Now().Add(-time.Minute)); err != nil || got != want {
			t.Errorf("DeclinedSince(%s) = %v, %v", digest, got, err)
		}
	}
	if got, _ := s.DeclinedSince("alice", "d2", time.Now().Add(time.Minute)); got {
		t.Error("an older no still counts")
	}
	if got, _ := s.DeclinedSince("bob", "d2", time.Now().Add(-time.Minute)); got {
		t.Error("another profile's no counts")
	}

	add("just-approved", "alice", "d6", time.Minute)
	if err := s.ApproveBatch("just-approved", "web"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawApproval("just-approved"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovedFor("alice", "d6"); err != nil {
		t.Errorf("withdrew an answered request: %v", err)
	}

	add("gone", "alice", "d5", time.Minute)
	if err := s.WithdrawApproval("gone"); err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveBatch("gone", "web"); err == nil {
		t.Error("approved a withdrawn request")
	}
	if got, _ := s.DeclinedSince("alice", "d5", time.Now().Add(-time.Minute)); got {
		t.Error("a withdrawn request counts as a no")
	}

	add("old", "alice", "d4", -time.Second)
	if err := s.DeclineBatch("old"); !errors.Is(err, ErrNoPendingApproval) {
		t.Errorf("declined an expired request: %v", err)
	}
}

// A question can hold a birth date or a phone number. Once it is over, only
// the letters sent are kept, for the progress of that send.
func TestEndedQuestionsAreForgotten(t *testing.T) {
	s := newTestStore(t)
	text := func(id string) (out string) {
		if err := s.queryRow(`SELECT preview FROM batch_approvals WHERE plan_id = ?`, id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	add := func(id, preview string, ttl time.Duration) {
		t.Helper()
		if err := s.CreateBatchApproval(BatchApproval{PlanID: id, ProfileID: "default", Digest: id, Preview: preview, ExpiresAt: time.Now().Add(ttl)}); err != nil {
			t.Fatal(err)
		}
	}
	const profile = `{"ask":{"kind":"profile","changes":["born 1990-01-02"]}}`
	const letters = `{"ask":{"kind":"letters","count":1,"companies":["Acme"]}}`
	const batch = `{"ask":{"kind":"batch"},"profile_fields":{"date_of_birth":"1990-01-02"},"emails":[{"broker_id":"acme","body":"born 1990-01-02"}]}`
	add("old", profile, -time.Second)
	add("open", profile, time.Minute)
	for _, id := range []string{"used", "sent", "batch", "no", "withdrawn", "broken"} {
		preview := profile
		switch id {
		case "sent":
			preview = letters
		case "batch":
			preview = batch
		case "broken":
			preview = "born 1990-01-02"
		}
		add(id, preview, time.Minute)
	}
	for _, id := range []string{"used", "sent", "batch", "broken"} {
		if err := s.ApproveBatch(id, "web"); err != nil {
			t.Fatal(err)
		}
		if err := s.ConsumeBatchApproval("default", id, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeclineBatch("no"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawApproval("withdrawn"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"old": "{}", "used": "{}", "no": "{}", "withdrawn": "{}", "broken": "{}", "sent": letters, "open": profile,
		"batch": `{"used":true,"ask":{"kind":"batch"},"emails":[{"broker_id":"acme"}]}`} {
		if got := text(id); got != want {
			t.Errorf("%s: preview = %s, want %s", id, got, want)
		}
	}
}

// A stop takes back what was approved and not used, of that kind and profile
// only, and is no answer: the same may be asked again at once.
func TestTakeBackOpen(t *testing.T) {
	s := newTestStore(t)
	for id, row := range map[string][2]string{
		"pending": {"a", "letters"}, "approved": {"a", "letters"}, "used": {"a", "letters"}, "other kind": {"a", "everyone"}, "other profile": {"b", "letters"},
	} {
		if err := s.CreateBatchApproval(BatchApproval{PlanID: id, ProfileID: row[0], Digest: id, Preview: `{"ask":{"kind":"` + row[1] + `"}}`, ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
		if id == "pending" {
			continue
		}
		if err := s.ApproveBatch(id, "web"); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(
		s.CreateBatchApproval(BatchApproval{PlanID: "broken", ProfileID: "a", Digest: "broken", Preview: "{", ExpiresAt: time.Now().Add(time.Minute)}),
		s.ConsumeBatchApproval("a", "used", "used"), s.TakeBackOpen("a", "letters"),
	); err != nil {
		t.Fatal(err)
	}
	for id, profile := range map[string]string{"pending": "a", "approved": "a", "used": "a", "other kind": "a", "other profile": "b"} {
		_, err := s.ApprovedFor(profile, id)
		if stays := id == "other kind" || id == "other profile"; stays != (err == nil) {
			t.Errorf("%s: %v", id, err)
		}
		declined, err := s.DeclinedSince(profile, id, time.Now().Add(-time.Minute))
		if err != nil || declined {
			t.Errorf("%s declined = %v, %v", id, declined, err)
		}
	}
	if s.ApproveBatch("pending", "web") == nil {
		t.Error("approved after the stop")
	}
	if got, _ := s.PendingBatchApprovals(); len(got) != 1 || got[0].PlanID != "broken" {
		t.Errorf("still waiting: %+v", got)
	}
}
