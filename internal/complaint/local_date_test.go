// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package complaint

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/evidence"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/template"
	"github.com/justinjdev/outis/internal/testenv"
)

// The evidence report and the complaint built from it name the local day of
// each request and reply, and a deadline counted from that day.
func TestReportAndComplaintCiteTheLocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		store, err := history.NewStore(filepath.Join(t.TempDir(), "h.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = store.Close() }()
		second := sent.AddDate(0, 0, 32)
		for tmpl, at := range map[string]time.Time{"privacyau": sent, "privacyau-followup": second} {
			if err := store.Add(&history.Record{BrokerID: "acme", BrokerName: "Acme", Email: "p@acme.example", Template: tmpl, Status: history.StatusSent, SentAt: at}); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Add(&history.Record{BrokerID: "texan", BrokerName: "Texan", Email: "p@texan.example", Template: "tdpsa", Status: history.StatusSent, SentAt: sent}); err != nil {
			t.Fatal(err)
		}
		replied := sent.AddDate(0, 0, 3)
		if err := store.AddBrokerResponse(&history.BrokerResponse{BrokerID: "acme", BrokerName: "Acme", ResponseType: "pending", EmailSubject: "We got it", ReceivedAt: replied}); err != nil {
			t.Fatal(err)
		}
		requests, err := store.GetAllRequests("")
		if err != nil {
			t.Fatal(err)
		}
		replies, err := store.GetBrokerResponses("", "", false, -1)
		if err != nil {
			t.Fatal(err)
		}
		engine, err := template.NewEngine()
		if err != nil {
			t.Fatal(err)
		}
		now := sent.AddDate(0, 0, 90)
		db := &broker.BrokerDatabase{Brokers: []broker.Broker{{ID: "acme", Name: "Acme", Email: "p@acme.example"}, {ID: "texan", Name: "Texan", Email: "p@texan.example"}}}
		r := evidence.Build(config.Profile{FirstName: "Jane", LastName: "Sample", Country: "AU"}, requests, replies, db, engine, time.Time{}, now)

		const day = "2 January 2006"
		page, err := evidence.RenderHTML(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"on " + sent.Format(day+", 15:04 MST"), "on " + replied.Format(day+", 15:04 MST"),
			"<dd>" + sent.AddDate(0, 0, 30).Format(day) + "</dd>", "<dd>" + sent.AddDate(0, 0, 45).Format(day) + "</dd>",
			"On " + sent.Format(day) + " I sent you", "Jane Sample\n" + sent.Format(day),
		} {
			if !strings.Contains(string(page), want) {
				t.Errorf("the report lacks %q", want)
			}
		}

		files, _, err := Generate(&r, []string{"acme"}, "", now, false)
		if err != nil || len(files) != 1 {
			t.Fatalf("%v %v", files, err)
		}
		for _, want := range []string{
			sent.Format(isoDay), replied.Format(isoDay), sent.AddDate(0, 0, 30).Format(isoDay),
			"On " + second.Format(isoDay) + " I complained", "by " + second.AddDate(0, 0, 30).Format(isoDay),
		} {
			if !strings.Contains(files[0].Text, want) {
				t.Errorf("the complaint lacks %q:\n%s", want, files[0].Text)
			}
		}
	})
}
