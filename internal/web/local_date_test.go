// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/justinjdev/outis/internal/testenv"
)

func TestHomeNamesTheLocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		s := lettersServer(t, smtptest.Start(t))
		asked(t, s, "infopay", sent, "")
		asked(t, s, "beenverified", sent, history.PipelineConfirmed)
		if err := s.historyStore.AddBrokerResponse(&history.BrokerResponse{ProfileID: "default", BrokerID: "beenverified", BrokerName: "beenverified", ResponseType: "success", ReceivedAt: sent}); err != nil {
			t.Fatal(err)
		}
		if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: "form", BrokerName: "form", Template: history.MethodForm, SentMethod: history.MethodForm, Status: history.StatusSent, SentAt: sent}); err != nil {
			t.Fatal(err)
		}
		if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: "other", BrokerName: "other", Template: "generic", Status: history.StatusSent, SentAt: sent}); err != nil {
			t.Fatal(err)
		}
		requests, err := s.latestRequests("default")
		if err != nil {
			t.Fatal(err)
		}
		replies, err := s.historyStore.GetBrokerResponses("default", "success", false, -1)
		if err != nil || len(replies) != 1 {
			t.Fatal(replies, err)
		}
		day, due := sent.Format(noteDay), sent.AddDate(0, 0, 45).Format(noteDay)
		for _, c := range []struct {
			id        string
			confirmed time.Time
			after     int // days
			want      string
		}{
			{"infopay", time.Time{}, 5, "Must answer by " + due},
			{"infopay", time.Time{}, 50, "No answer by " + due},
			{"beenverified", replies[0].ReceivedAt, 5, "Confirmed " + day},
			{"form", time.Time{}, 5, "You sent its form " + day},
			{"other", time.Time{}, 5, "Asked " + day},
		} {
			if _, note, _ := actions.Standing(BrokerWithStatus{}, requests[c.id], "", c.confirmed, sent.AddDate(0, 0, c.after)); note != c.want {
				t.Errorf("%s after %d days: %q, want %q", c.id, c.after, note, c.want)
			}
		}
	})
}
