// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"testing"
	"time"
)

func TestMarkLinkOpened(t *testing.T) {
	sent := time.Now().Add(-48 * time.Hour)
	for before, want := range map[PipelineStatus]PipelineStatus{
		PipelineAwaitingConfirmation: PipelineLinkOpened,
		PipelineFailed:               PipelineLinkOpened, // a link that failed at first
		PipelineRejected:             PipelineLinkOpened,
		PipelineNoData:               PipelineNoData,
		PipelineConfirmed:            PipelineConfirmed,
	} {
		s := newTestStore(t)
		if err := s.Add(&Record{ProfileID: "p", BrokerID: "acme", Status: StatusSent, SentAt: sent}); err != nil {
			t.Fatal(err)
		}
		if err := s.OverridePipelineStatus("p", "acme", before); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkLinkOpened("p", "acme"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.GetBrokerStatus("p", "acme"); got.Pipeline != want {
			t.Errorf("%s: %s, want %s", before, got.Pipeline, want)
		}
	}
}

// An opened link leaves the list, a second link comes back onto it, and the
// company's answer still settles the request.
func TestAfterALinkIsOpened(t *testing.T) {
	s := newTestStore(t)
	sent := time.Now().Add(-48 * time.Hour)
	if err := s.Add(&Record{ProfileID: "p", BrokerID: "acme", Status: StatusSent, SentAt: sent}); err != nil {
		t.Fatal(err)
	}
	reply := func(kind, url string, after time.Duration) {
		t.Helper()
		if err := s.AddBrokerResponse(&BrokerResponse{ProfileID: "p", BrokerID: "acme", ResponseType: kind, ConfirmURL: url, Confidence: 0.9, ReceivedAt: sent.Add(after)}); err != nil {
			t.Fatal(err)
		}
	}
	open := func(want int, when string) {
		t.Helper()
		a, err := s.GetActionItems("p")
		if err != nil || len(a.Confirms) != want {
			t.Errorf("%s: %d links to open, want %d (%v)", when, len(a.Confirms), want, err)
		}
		links, err := s.StoredLinks("p", "confirmation_required", "", "", true, PipelineConfirmed, func(r BrokerResponse) string { return r.ConfirmURL }, "")
		if err != nil || (len(links) > 0) != (want > 0) {
			t.Errorf("%s: %v %v", when, links, err)
		}
	}
	link := func(url string, after time.Duration) {
		t.Helper()
		reply("confirmation_required", url, after)
		if err := s.UpdatePipelineStatus("p", "acme", PipelineAwaitingConfirmation); err != nil {
			t.Fatal(err)
		}
	}
	opened := func() {
		t.Helper()
		if err := s.MarkLinkOpened("p", "acme"); err != nil {
			t.Fatal(err)
		}
	}
	link("https://acme.example/c?1", time.Hour)
	open(1, "asked")
	opened()
	open(0, "opened")
	link("https://acme.example/c?2", 2*time.Hour)
	open(1, "asked again")
	opened()
	reply("no_data_held", "", 3*time.Hour)
	if err := s.ResolveFinalReply("p", "acme", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetBrokerStatus("p", "acme"); got.Pipeline != PipelineNoData {
		t.Errorf("after its answer: %s", got.Pipeline)
	}
}

// A company whose form was filled in may still say that it holds nothing.
func TestNoDataAfterTheForm(t *testing.T) {
	s := newTestStore(t)
	sent := time.Now().Add(-48 * time.Hour)
	if err := s.Add(&Record{ProfileID: "p", BrokerID: "acme", Status: StatusSent, SentAt: sent}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePipelineStatus("p", "acme", PipelineFormFilled); err != nil {
		t.Fatal(err)
	}
	if err := s.AddBrokerResponse(&BrokerResponse{ProfileID: "p", BrokerID: "acme", ResponseType: "no_data_held", Confidence: 0.9, ReceivedAt: sent.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveFinalReply("p", "acme", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetBrokerStatus("p", "acme"); got.Pipeline != PipelineNoData {
		t.Errorf("%s", got.Pipeline)
	}
}
