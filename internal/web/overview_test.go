// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"html"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// The assistant reads Env.Overview; the person reads this page.
func TestHomeShowsTheOverviewsGroups(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	now := time.Now()
	asked(t, s, "infopay", now, "")
	asked(t, s, "whitepages", now, history.PipelineRejected)
	asked(t, s, "beenverified", now, history.PipelineConfirmed)
	page := homePage(t, s)
	o, err := s.act().Overview(s.getConfig().GetProfiles()[0], now)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Groups) != 4 {
		t.Fatalf("%d groups", len(o.Groups))
	}
	for _, g := range o.Groups {
		section := inGroup(t, page, g.ID)
		if n := strings.Count(section, "who-note"); n != min(len(g.Companies), homeRows) || n == 0 {
			t.Errorf("%s: the page lists %d of %d companies", g.ID, n, len(g.Companies))
		}
		for _, c := range g.Companies[:min(len(g.Companies), homeRows)] {
			if !strings.Contains(section, c.Name) || !strings.Contains(html.UnescapeString(section), c.Note) {
				t.Errorf("%s: the page lacks %q, %q", g.ID, c.Name, c.Note)
			}
		}
	}
}
