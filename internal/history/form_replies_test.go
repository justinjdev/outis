// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"path/filepath"
	"testing"
	"time"
)

// While a company has been asked to handle it by email, its form is not on the
// person's list. It comes back if the company insists or stays silent.
func TestFormIsOffTheListWhileTheReplyWaits(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	now := time.Now()
	if err := s.Add(&Record{ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", Status: StatusSent, SentAt: now.AddDate(0, 0, -5)}); err != nil {
		t.Fatal(err)
	}
	form := &BrokerResponse{ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", ResponseType: "form_required", FormURL: "https://acme.example/f", MessageID: "<1@x>", ReceivedAt: now.Add(-time.Hour)}
	if err := s.AddBrokerResponse(form); err != nil {
		t.Fatal(err)
	}
	forms := func() int {
		t.Helper()
		a, err := s.GetActionItems("p")
		if err != nil {
			t.Fatal(err)
		}
		return len(a.Forms)
	}
	if err := s.ClaimFormReply("p", "acme"); err != nil {
		t.Fatal(err)
	}
	if forms() != 1 {
		t.Error("an unfinished reply took the form off the list")
	}
	if err := s.ClaimFormReply("p", "acme"); err == nil {
		t.Error("claimed twice")
	}
	if err := s.FinishFormReply("p", "acme", form.ID, true); err != nil {
		t.Fatal(err)
	}
	if forms() != 0 {
		t.Error("the form is still on the list after the reply went out")
	}
	if n, err := s.CountSentSince("p", now.Add(-time.Hour)); err != nil || n != 1 {
		t.Errorf("the reply is not counted as a sent mail: %d %v", n, err)
	}
	if w, err := s.FormRepliesWaiting("p", now.AddDate(0, 0, 46)); err != nil || len(w) != 0 {
		t.Errorf("still waiting after 46 days: %v %v", w, err)
	}
	if err := s.AddBrokerResponse(&BrokerResponse{ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", ResponseType: "form_required", MessageID: "<2@x>", ReceivedAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if forms() != 1 {
		t.Error("it insisted on the form, which is not back on the list")
	}
}
