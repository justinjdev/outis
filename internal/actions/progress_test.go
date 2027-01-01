// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
)

func approvedSend(t *testing.T, s *history.Store, preview string) {
	t.Helper()
	if err := s.CreateBatchApproval(history.BatchApproval{PlanID: "plan", ProfileID: "default", Digest: "d", Preview: preview, ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveBatch("plan", "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeBatchApproval("default", "plan", "d"); err != nil {
		t.Fatal(err)
	}
}

func TestProgress(t *testing.T) {
	e := testEnv(t)
	p := e.Cfg.GetProfiles()[0]
	e.Brokers = &broker.BrokerDatabase{}
	for _, id := range []string{"one", "two", "three", "four", "five", "other"} {
		e.Brokers.Brokers = append(e.Brokers.Brokers, broker.Broker{ID: id, Name: id + "  Inc", Email: "privacy@" + id + ".example"})
	}
	add := func(id string, status history.Status, at time.Time) {
		t.Helper()
		if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: id + "  Inc", Status: status, SentAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	progress := func() Progress {
		t.Helper()
		got, err := e.Progress(p)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := progress(); !got.Approved.IsZero() || got.Running || got.DailyLimit == 0 {
		t.Errorf("nothing approved: %+v", got)
	}

	add("one", history.StatusSent, time.Now().Add(-time.Hour)) // before the yes
	approvedSend(t, e.Store, `{"ask":{"kind":"letters","count":5,"companies":["one Inc","two Inc","three Inc","four Inc","five Inc"]}}`)
	if got := progress(); got.Total != 5 || got.Left != 5 || got.Approved.IsZero() || !got.Starting {
		t.Errorf("just approved: %+v", got)
	}
	add("one", history.StatusSent, time.Now())
	add("two", history.StatusFailed, time.Now())
	add("three", history.StatusUnconfirmed, time.Now())
	add("three", history.StatusFailed, time.Now()) // a later try says nothing about the first
	add("other", history.StatusSent, time.Now())   // not part of it
	if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: "five", BrokerName: "five Inc", Template: history.MethodForm, SentMethod: history.MethodForm, Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err) // its form, not its letter
	}
	// closed halfway through a letter: its start was noted, its end was not
	if err := e.Store.StartSend(&history.Record{ProfileID: "default", BrokerID: "four", BrokerName: "four Inc", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	// what a new process sees
	again, err := Load(e.ConfigPath, "", e.Store, "mcp:again")
	if err != nil {
		t.Fatal(err)
	}
	again.Brokers = e.Brokers
	e = again
	if got := progress(); got.Running || got.Total != 5 || got.Sent != 1 || got.Failed != 1 || got.Unconfirmed != 2 || got.Left != 1 || got.Starting {
		t.Errorf("after a restart: %+v", got)
	}

	release, ok, err := schedule.TryLock(e.DataDir)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got := progress(); !got.Running || got.Unconfirmed != 1 || got.Left != 2 {
		t.Errorf("while another Outis sends: %+v", got)
	}
	release()

	_ = e.Store.Close()
	if _, err := e.Progress(p); err == nil {
		t.Error("an unreadable history looks like no progress")
	}
}

// Names change and repeat, so the IDs the yes was given for decide.
func TestProgressGoesByID(t *testing.T) {
	e := testEnv(t)
	p := e.Cfg.GetProfiles()[0]
	approvedSend(t, e.Store, `{"ask":{"kind":"batch","count":3,"companies":["One, email to x","Two","Three, its form"]},"emails":[{"broker_id":"one"},{"broker_id":"two"}]}`)
	got, err := e.Progress(p)
	if err != nil || got.Total != 2 || got.Left != 2 || got.Starting || !got.Batch {
		t.Errorf("nothing sent yet: %+v, %v", got, err)
	}
	for id, name := range map[string]string{"one": "Renamed since", "three": "Two"} {
		if err := e.Store.Add(&history.Record{ProfileID: "default", BrokerID: id, BrokerName: name, Status: history.StatusSent, SentAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if got, err = e.Progress(p); err != nil || got.Sent != 1 || got.Left != 1 {
		t.Errorf("one of two sent: %+v, %v", got, err)
	}
}
