// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/testenv"
)

// "Only requests since" means the person's own midnight, like the days the report prints.
func TestExportSinceIsALocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		s := smokeServer(t)
		if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: "acme", BrokerName: "Acme Data", Email: "privacy@acme.example", Template: "gdpr", Status: history.StatusSent, SentAt: sent}); err != nil {
			t.Fatal(err)
		}
		for since, want := range map[string]bool{
			sent.Format(time.DateOnly):                  true,
			sent.AddDate(0, 0, 1).Format(time.DateOnly): false,
		} {
			rec := do(t, s, http.MethodGet, "/export?format=json&since="+since, false)
			if got := strings.Contains(rec.Body.String(), "Acme Data"); rec.Code != http.StatusOK || got != want {
				t.Errorf("since %s: status %d, listed %v, want %v", since, rec.Code, got, want)
			}
		}
	})
}
