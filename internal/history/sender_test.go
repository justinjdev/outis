// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"testing"
	"time"
)

func TestSenderCheckSurvivesTheDecision(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sender SenderCheck
		held   bool
		want   SenderCheck
	}{
		{"not checked", SenderNotChecked, false, SenderNotChecked},
		{"held", SenderUnconfirmed, true, SenderUnconfirmed},
		{"unconfirmed", SenderUnconfirmed, false, SenderUnconfirmed},
		{"confirmed", SenderConfirmed, false, SenderConfirmed},
	} {
		for what, decide := range map[string]func(*Store, int64) error{
			"sorted":    func(s *Store, id int64) error { return s.SetBrokerResponseType(id, "p", "rejected") },
			"reviewed":  func(s *Store, id int64) error { return s.MarkBrokerResponseReviewed(id, "p") },
			"dismissed": func(s *Store, id int64) error { return s.DismissBrokerResponse(id, "p") },
		} {
			s := newTestStore(t)
			r := &BrokerResponse{ProfileID: "p", BrokerID: "acme", ResponseType: "success", NeedsReview: true, Sender: tc.sender, Unverified: tc.held, ReceivedAt: time.Now()}
			if err := s.AddBrokerResponse(r); err != nil {
				t.Fatal(err)
			}
			if got := findBrokerResponseByID(t, s, r.ID); got.Sender != tc.want || got.Unverified != tc.held {
				t.Errorf("%s: stored as %d, held %v", tc.name, got.Sender, got.Unverified)
			}
			if err := decide(s, r.ID); err != nil {
				t.Fatal(err)
			}
			if got := findBrokerResponseByID(t, s, r.ID); got.Sender != tc.want || what != "dismissed" && got.Unverified {
				t.Errorf("%s, %s: sender %d, held %v", tc.name, what, got.Sender, got.Unverified)
			}
		}
	}
}

// StageAfter must foretell what sorting then does, and change nothing itself.
func TestStageAfterForetellsSorting(t *testing.T) {
	sent := time.Now().Add(-48 * time.Hour)
	for from := range pipelineRank {
		for kind := range manualReplyStatus {
			for when, change := range map[string]func(*Store, *BrokerResponse){
				"newest":      func(*Store, *BrokerResponse) {},
				"before sent": func(_ *Store, r *BrokerResponse) { r.ReceivedAt = sent.Add(-time.Hour) },
				"overtaken": func(s *Store, r *BrokerResponse) {
					if err := s.AddBrokerResponse(&BrokerResponse{ProfileID: "p", BrokerID: "acme", ResponseType: "pending", ReceivedAt: r.ReceivedAt.Add(time.Hour)}); err != nil {
						t.Fatal(err)
					}
				},
			} {
				s := newTestStore(t)
				if err := s.Add(&Record{ProfileID: "p", BrokerID: "acme", Status: StatusSent, SentAt: sent}); err != nil {
					t.Fatal(err)
				}
				if err := s.OverridePipelineStatus("p", "acme", from); err != nil {
					t.Fatal(err)
				}
				r := &BrokerResponse{ProfileID: "p", BrokerID: "acme", ResponseType: "unknown", NeedsReview: true, ReceivedAt: sent.Add(time.Hour)}
				change(s, r)
				if err := s.AddBrokerResponse(r); err != nil {
					t.Fatal(err)
				}
				stage := func() PipelineStatus {
					l, err := s.LatestRequests("p")
					if err != nil {
						t.Fatal(err)
					}
					return l[0].PipelineStatus
				}
				now, after, err := s.StageAfter("p", "acme", func(t *Store) error { return t.SetBrokerResponseType(r.ID, "p", kind) })
				if err != nil || now != from || stage() != from || findBrokerResponseByID(t, s, r.ID).ResponseType != "unknown" {
					t.Fatalf("%s to %s, %s: now %s, %v, or it changed something", from, kind, when, now, err)
				}
				if err := s.SetBrokerResponseType(r.ID, "p", kind); err != nil {
					t.Fatal(err)
				}
				if got := stage(); got != after {
					t.Errorf("%s to %s, %s: foretold %s, got %s", from, kind, when, after, got)
				}
			}
		}
	}
}
