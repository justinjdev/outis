// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func aiStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestAIReviewRoundTrip(t *testing.T) {
	s := aiStore(t)
	in := &AIReview{ResponseID: 7, ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", RequestID: 3, Action: "you", Summary: "Wants ID", Quote: "send ID", Deadline: "2027-01-30",
		Asked: []string{"phone", "other"}, Extension: true, Draft: "Hello", Reason: "asks for ID", State: AIRetry, Tries: 1, Cost: 0.01, InputTokens: 10, OutputTokens: 5}
	if err := s.SaveAIReview(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.AIReview(7, "p")
	if err != nil || got == nil {
		t.Fatal(got, err)
	}
	if got.Summary != "Wants ID" || got.RequestID != 3 || !got.Extension || !slices.Equal(got.Asked, in.Asked) || got.Deadline != "2027-01-30" || got.CreatedAt.IsZero() {
		t.Errorf("got %+v", got)
	}
	created := got.CreatedAt
	got.State, got.Tries = AIWaiting, 2
	if err := s.SaveAIReview(got); err != nil {
		t.Fatal(err)
	}
	list, err := s.AIReviews("p", AIWaiting, -1)
	if err != nil || len(list) != 1 || list[0].Tries != 2 || !list[0].CreatedAt.Equal(created) {
		t.Errorf("list = %+v %v", list, err)
	}
	if other, err := s.AIReview(7, "q"); err != nil || other != nil {
		t.Errorf("another profile sees it: %+v %v", other, err)
	}
}

func TestAISpendingCoversEveryProfile(t *testing.T) {
	s := aiStore(t)
	now := time.Now()
	for _, r := range []AIReview{
		{ResponseID: 1, ProfileID: "p", Cost: 0.5}, {ResponseID: 2, ProfileID: "q", Cost: 0.5},
		{ResponseID: 3, ProfileID: "p", Cost: 4, CreatedAt: now.AddDate(0, -2, 0)},
	} {
		r.State = AIDone
		if err := s.SaveAIReview(&r); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.AISpentSince(now.Add(-time.Hour)); err != nil || got != 1 {
		t.Errorf("spent = %v %v, want 1", got, err)
	}
}

func TestCloseAIReviews(t *testing.T) {
	s := aiStore(t)
	for id, state := range map[int64]string{1: AIWaiting, 2: AIQueued, 3: AISent, 4: AIWaiting} {
		if err := s.SaveAIReview(&AIReview{ResponseID: id, ProfileID: "p", BrokerID: "acme", State: state}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveAIReview(&AIReview{ResponseID: 5, ProfileID: "p", BrokerID: "other", State: AIWaiting}); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseAIReviews("p", "acme", 4); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{1: AIDone, 2: AIDone, 3: AISent, 4: AIWaiting, 5: AIWaiting} {
		if r, _ := s.AIReview(id, "p"); r.State != want {
			t.Errorf("%d is %s, want %s", id, r.State, want)
		}
	}
}

func TestAIReplySlot(t *testing.T) {
	s := aiStore(t)
	claim := func(slot string) error { return s.ClaimAIReply("p", "acme", slot) }
	if err := claim("appeal:1"); err != nil {
		t.Fatal(err)
	}
	if claim("appeal:1") == nil {
		t.Error("claimed twice")
	}
	if n, err := s.CountSentSince("p", time.Now().Add(-time.Hour)); err != nil || n != 1 {
		t.Errorf("a letter that may have gone out is not counted: %d %v", n, err)
	}
	if err := s.FinishAIReply("p", "acme", "appeal:1", true); err != nil {
		t.Fatal(err)
	}
	if err := claim("details:1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseAIReply("p", "acme", "details:1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.AIReplies("p")
	if err != nil || !slices.Equal(got["acme"], []string{"appeal:1"}) {
		t.Errorf("slots = %v %v", got, err)
	}
	if n, _ := s.CountSentSince("p", time.Now().Add(-time.Hour)); n != 1 {
		t.Errorf("counted %d, want 1", n)
	}
}
