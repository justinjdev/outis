// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"testing"
	"time"
)

// What a letter said must survive, or the evidence report would show details
// that were never sent.
func TestDetailsSurviveTheDatabaseAndTheJournal(t *testing.T) {
	rec := func(d Details) *Record {
		return &Record{BrokerID: "b", BrokerName: "B", Email: "b@example.com", Template: "gdpr", Status: StatusSent, SentAt: time.Now(), Details: d}
	}
	levels := []Details{DetailsFull, DetailsMinimal, DetailsArea}
	stored, journal := newTestStore(t), newTestStore(t)
	for i, d := range levels {
		if err := stored.Add(rec(d)); err != nil {
			t.Fatal(err)
		}
		r := rec(d)
		r.BrokerID = string(rune('a' + i))
		if err := journal.JournalUnrecordedSend(r); err != nil {
			t.Fatal(err)
		}
	}
	journal.replayUnrecorded()
	for name, s := range map[string]*Store{"database": stored, "journal": journal} {
		all, err := s.GetAllRequests(DefaultProfileID)
		if err != nil || len(all) != len(levels) {
			t.Fatalf("%s: %d records, %v", name, len(all), err)
		}
		seen := map[Details]int{}
		for _, r := range all {
			seen[r.Details]++
		}
		for _, d := range levels {
			if seen[d] != 1 {
				t.Errorf("%s: level %d read back %d times", name, d, seen[d])
			}
		}
	}
}
