// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLastApprovedSend(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	use := func(id, profile, preview string, approve, consume bool) {
		t.Helper()
		if err := s.CreateBatchApproval(BatchApproval{PlanID: id, ProfileID: profile, Digest: id, Preview: preview, ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
		if approve {
			if err := s.ApproveBatch(id, "test"); err != nil {
				t.Fatal(err)
			}
		}
		if consume {
			if err := s.ConsumeBatchApproval(profile, id, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	none := func(what string) {
		t.Helper()
		if got, err := s.LastApprovedSend("pat"); err != nil || got != nil {
			t.Errorf("%s: %+v, %v", what, got, err)
		}
	}
	none("nothing approved")
	letters := `{"ask":{"kind":"letters","count":2,"companies":["One","Two"]}}`
	use("waiting", "pat", letters, false, false)
	use("unused", "pat", letters, true, false)
	use("declined", "pat", letters, false, false)
	if err := s.DeclineBatch("declined"); err != nil {
		t.Fatal(err)
	}
	use("sams", "sam", letters, true, true)
	use("other-kind", "pat", `{"ask":{"kind":"reply","text":"letters"}}`, true, true)
	use("broken", "pat", `{`, true, true)
	none("no used yes to letters")

	before := time.Now()
	use("first", "pat", `{"ask":{"kind":"letters","count":1,"companies":["Old"]}}`, true, true)
	time.Sleep(2 * time.Millisecond)
	use("second", "pat", letters, true, true)
	use("later", "pat", `{"ask":{"kind":"settings"}}`, true, true)
	got, err := s.LastApprovedSend("pat")
	if err != nil || got == nil || got.Count != 2 || !slices.Equal(got.Companies, []string{"One", "Two"}) || got.At.Before(before) {
		t.Errorf("last send: %+v, %v", got, err)
	}

	mails := `"emails":[{"broker_id":"one","to":"a@one.example"},{"broker_id":"two"}]`
	use("with-ids", "pat", `{"ask":{"kind":"letters","count":2,"companies":["One","Two"]},`+mails+`}`, true, true)
	if got, err = s.LastApprovedSend("pat"); err != nil || got.Kind != "letters" || !slices.Equal(got.BrokerIDs, []string{"one", "two"}) {
		t.Errorf("with IDs: %+v, %v", got, err)
	}
	time.Sleep(2 * time.Millisecond)
	use("batch", "pat", `{"ask":{"kind":"batch","count":3,"companies":["One, email to a@one.example","Two","Three, its form"]},`+mails+`}`, true, true)
	use("forms-only", "pat", `{"ask":{"kind":"batch","count":1,"companies":["Three, its form"]},"emails":[]}`, true, true)
	if got, err = s.LastApprovedSend("pat"); err != nil || got.Kind != "batch" || got.Count != 2 || !slices.Equal(got.BrokerIDs, []string{"one", "two"}) {
		t.Errorf("a batch counts its letters: %+v, %v", got, err)
	}

	// a coarse clock gives several the same time: the one made last counts
	if _, err := s.exec(`UPDATE batch_approvals SET consumed_at = ?`, before.UTC()); err != nil {
		t.Fatal(err)
	}
	if got, err = s.LastApprovedSend("pat"); err != nil || got.Kind != "batch" {
		t.Errorf("all at the same time: %+v, %v", got, err)
	}
}

func TestRequestsSince(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	at := time.Now().In(time.FixedZone("far", 9*3600))
	for id, r := range map[string]Record{
		"before": {ProfileID: "pat", SentAt: at.Add(-time.Second)},
		"at":     {ProfileID: "pat", SentAt: at},
		"after":  {ProfileID: "pat", SentAt: at.Add(time.Second)},
		"sams":   {ProfileID: "sam", SentAt: at.Add(time.Second)},
	} {
		r.BrokerID, r.Status = id, StatusSent
		if err := s.Add(&r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RequestsSince("pat", at)
	if err != nil || len(got) != 2 || got[0].BrokerID != "at" || got[1].BrokerID != "after" {
		t.Errorf("%+v, %v", got, err)
	}
}
