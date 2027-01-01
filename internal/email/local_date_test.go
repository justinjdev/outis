// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package email

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/template"
	"github.com/justinjdev/outis/internal/testenv"
)

func TestFollowUpsCiteTheLocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		engine, err := template.NewEngine()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct{ tmpl, lang, layout string }{
			{"gdpr", "", "January 2, 2006"}, {"gdpr", "de", time.DateOnly}, {"ukgdpr", "", "2 January 2006"},
			{"privacyau", "", "2 January 2006"}, {"kvkk", "", time.DateOnly},
		} {
			store, err := history.NewStore(filepath.Join(t.TempDir(), "h.db"))
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Add(&history.Record{ProfileID: "p", BrokerID: "acme", BrokerName: "Acme", Template: c.tmpl, Status: history.StatusSent, SentAt: sent}); err != nil {
				t.Fatal(err)
			}
			b := broker.Broker{ID: "acme", Name: "Acme", Language: c.lang}
			l := ChooseLetter(store, true, c.tmpl, "p", b, sent.AddDate(0, 0, 40))
			_ = store.Close()
			mail, err := l.Render(engine, config.Profile{FirstName: "Jane", LastName: "Sample"}, b)
			if err != nil {
				t.Fatal(err)
			}
			if !history.IsFollowUp(l.Template) || !strings.Contains(mail.Body, sent.Format(c.layout)) {
				t.Errorf("%s %s does not cite %s:\n%s", l.Template, c.lang, sent.Format(c.layout), mail.Body)
			}
		}
	})
}
