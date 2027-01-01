// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"testing"
	"time"
)

// A question that leaves out what it must say is not one a person can answer.
func TestExplains(t *testing.T) {
	full := AskFacts{"title": {"Send?"}, "to": {"a@example.com"}, "from": {"b@example.com"}, "text": {"Hello"}}
	if !full.Explains("reply") || full.Explains("unheard of") || full.Explains("letters") {
		t.Error("which questions say enough")
	}
	for _, blank := range [][]string{nil, {""}, {"a@example.com", " "}} {
		if (AskFacts{"title": {"Send?"}, "to": blank, "from": {"b@example.com"}, "text": {"Hello"}}).Explains("reply") {
			t.Errorf("to %q is enough", blank)
		}
	}
}

func TestHasHidden(t *testing.T) {
	for _, s := range []string{"", "Hello,\n\tÅsa 名前 🙂", "don’t"} {
		if HasHidden(s) {
			t.Errorf("%q has nothing hidden", s)
		}
	}
	for name, s := range map[string]string{"zero width": "a\u200bb", "right to left": "a\u202eb", "tag": "a\U000e0041b", "blank braille": "a\u2800b", "variation selector": "a\ufe01b", "control": "a\x1bb", "broken UTF-8": "a\xffb"} {
		if !HasHidden(s) {
			t.Errorf("%s passes", name)
		}
	}
}

func TestSenderUnconfirmed(t *testing.T) {
	for check, want := range map[SenderCheck]bool{SenderNotChecked: false, SenderConfirmed: false, SenderUnconfirmed: true, SenderFailed: true} {
		if check.Unconfirmed() != want {
			t.Errorf("%v: %v", check, !want)
		}
	}
}

func TestRestsUntil(t *testing.T) {
	sent := time.Date(2026, time.March, 2, 12, 0, 0, 0, time.UTC)
	st, recheck := BrokerStatus{LastSent: sent}, 100*24*time.Hour
	for stage, wait := range map[PipelineStatus]time.Duration{PipelineAwaitingResponse: AwaitingWait, PipelineFailed: ResendCooldown, PipelineConfirmed: recheck, PipelineNoData: recheck, PipelineFormFilled: recheck, PipelineLinkOpened: recheck} {
		if got := st.RestsUntil(stage, recheck); !got.Equal(sent.Add(wait)) {
			t.Errorf("%s: %v", stage, got)
		}
	}
	if st.Pipeline != "" {
		t.Error("it changed the status it was asked about")
	}
}

// A reply that certainly didn't go out may be tried again; any other may not.
func TestFormReplySlot(t *testing.T) {
	s := newTestStore(t)
	if err := s.ClaimFormReply("p", "acme"); err != nil {
		t.Fatal(err)
	}
	if s.ClaimFormReply("p", "acme") == nil {
		t.Error("taken twice")
	}
	if got, err := s.FormReplied("p"); err != nil || !got["acme"] || len(got) != 1 {
		t.Error(got, err)
	}
	if err := s.ReleaseFormReply("p", "acme"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.FormReplied("p"); err != nil || len(got) != 0 {
		t.Error(got, err)
	}
	if err := s.ClaimFormReply("p", "acme"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishFormReply("p", "acme", 7, true); err != nil {
		t.Fatal(err)
	}
	if s.ReleaseFormReply("p", "acme") == nil || s.ClaimFormReply("p", "acme") == nil {
		t.Error("a reply that went out can go again")
	}
}

func TestRepliesByMessageIDAndNotified(t *testing.T) {
	s := newTestStore(t)
	for _, r := range []*BrokerResponse{
		{ProfileID: "p", BrokerID: "acme", ResponseType: "pending", MessageID: "<one@example.com>", ReceivedAt: time.Now()},
		{ProfileID: "q", BrokerID: "acme", ResponseType: "pending", MessageID: "<one@example.com>", ReceivedAt: time.Now()},
		{ProfileID: "p", BrokerID: "beta", ResponseType: "pending", ReceivedAt: time.Now()},
	} {
		if err := s.AddBrokerResponse(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RepliesByMessageID()
	if err != nil || len(got) != 1 || len(got[NormalizeMessageID("<one@example.com>")]) != 2 {
		t.Errorf("%+v %v", got, err)
	}
	for id, state := range map[int64]string{1: AIWaiting, 2: AIRetry} {
		if err := s.SaveAIReview(&AIReview{ResponseID: id, ProfileID: "p", BrokerID: "acme", State: state}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkAIReviewsNotified("p"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]bool{1: true, 2: false} {
		if r, err := s.AIReview(id, "p"); err != nil || r == nil || r.Notified != want {
			t.Errorf("%d: %+v %v", id, r, err)
		}
	}
}
