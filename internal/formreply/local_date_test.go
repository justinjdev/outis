// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package formreply

import (
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/testenv"
)

func TestReplyCitesTheLocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		w := newWorld(t)
		w.now = sent.AddDate(0, 0, 5)
		w.refers("acme")
		if _, err := w.run(); err != nil || len(w.sender.got) != 1 {
			t.Fatalf("sent %v, %v", w.sender.got, err)
		}
		if body := w.sender.got[0].Body; !strings.Contains(body, sent.Format("January 2, 2006")) {
			t.Errorf("the reply does not cite %s:\n%s", sent.Format("January 2, 2006"), body)
		}
	})
}
