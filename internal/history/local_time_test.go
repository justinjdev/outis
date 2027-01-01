// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/testenv"
)

// Letters and pages format these times as they are, so each must come back on
// the day it was on this computer, while the file keeps UTC.
func TestStoredTimesComeBackInLocalTime(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		s := newTestStore(t)
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(s.Add(&Record{BrokerID: "x", BrokerName: "X", Email: "e", Template: "gdpr", Status: StatusSent, SentAt: sent}))
		reply := &BrokerResponse{BrokerID: "x", BrokerName: "X", ResponseType: "form_required", FormURL: "https://x.example", ReceivedAt: sent}
		must(s.AddBrokerResponse(reply))
		must(s.SaveAIReview(&AIReview{ResponseID: reply.ID, BrokerID: "x", State: AIWaiting}))
		must(s.AddPendingTask(&PendingTask{BrokerID: "x", BrokerName: "X", TaskType: TaskCaptcha}))
		must(s.AddListingCheck("", "x", CheckListed, ""))
		account := &AccountRequest{PlatformID: "kick", Status: "sent", SentAt: sent}
		must(s.AddAccountRequest(account))
		_, err := s.AddAccountReplyIfNew(&AccountReply{RequestID: account.ID, MessageID: "<a>", ReceivedAt: sent})
		must(err)
		for _, q := range []string{
			`UPDATE broker_responses SET created_at = ?`, `UPDATE ai_reviews SET updated_at = ?`, `UPDATE listing_checks SET checked_at = ?`,
			`UPDATE pending_tasks SET created_at = ?1, opened_at = ?1, completed_at = ?1`,
		} {
			_, err := s.exec(q, sent)
			must(err)
		}

		got := map[string]time.Time{}
		recent, err := s.GetRecentRequests("", 1)
		must(err)
		got["recent request"] = recent[0].SentAt
		latest, err := s.LatestRequests("")
		must(err)
		got["latest request"] = latest[0].SentAt
		status, err := s.GetBrokerStatus("", "x")
		must(err)
		got["last send"] = status.LastSent
		replies, err := s.GetBrokerResponses("", "", false, -1)
		must(err)
		got["reply"] = replies[0].ReceivedAt
		forms, err := s.GetFormsWithStatus("")
		must(err)
		got["form"] = forms[0].DetectedAt
		review, err := s.AIReview(reply.ID, "")
		must(err)
		got["decision"] = review.UpdatedAt
		tasks, err := s.GetPendingTasks("", "", "")
		must(err)
		got["task"], got["task opened"], got["task completed"] = tasks[0].CreatedAt, tasks[0].OpenedAt.Time, tasks[0].CompletedAt.Time
		checks, err := s.ListingChecks("", "")
		must(err)
		got["listing check"] = checks[0].CheckedAt
		accounts, err := s.AccountRequests("")
		must(err)
		got["account request"] = accounts["kick"].SentAt
		answers, err := s.AccountReplies("", "kick")
		must(err)
		got["account reply"] = answers[0].ReceivedAt
		for what, at := range got {
			if !at.Equal(sent) || at.Format(time.DateTime) != sent.Format(time.DateTime) {
				t.Errorf("%s = %v, want %v", what, at, sent)
			}
		}

		var stored string
		must(s.db.QueryRow(`SELECT CAST(sent_at AS TEXT) FROM removal_requests`).Scan(&stored))
		if !strings.Contains(stored, sent.UTC().Format("2006-01-02 15:04:05")) {
			t.Errorf("stored %q, want UTC", stored)
		}
	})
}

func TestNoTimeStaysNoTime(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, _ time.Time) {
		if at := parseFlexibleTimeString(sql.NullString{}); !at.IsZero() || at.Year() != 1 {
			t.Errorf("no time became %v", at)
		}
		if at := localTime(time.Time{}); at.Year() != 1 {
			t.Errorf("the zero time became %v", at)
		}
	})
}
