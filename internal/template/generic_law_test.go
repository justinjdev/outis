// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package template

import (
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// The GDPR doesn't cover people in the US, however few details the letter has.
func TestGenericLetterCitesTheGDPROnlyOutsideTheUS(t *testing.T) {
	e, err := NewEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		country, state string
		want           bool
	}{{"US", "Florida", false}, {"", "Texas", false}, {"BR", "", true}, {"", "", true}} {
		for _, d := range []history.Details{history.DetailsFull, history.DetailsArea, history.DetailsMinimal} {
			m, err := e.RenderAt("generic", config.Profile{FirstName: "A", LastName: "B", Email: "a@b.example", Country: c.country, State: c.state}, broker.Broker{Name: "Acme"}, time.Now(), d)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(m.Body, "GDPR"); got != c.want || !strings.Contains(m.Body, "may include:\n- the ") {
				t.Errorf("%q %q %v: cites the GDPR: %v\n%s", c.country, c.state, d, got, m.Body)
			}
		}
	}
}
