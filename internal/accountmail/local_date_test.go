// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package accountmail

import (
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/testenv"
)

func TestCooldownNamesTheLocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		// the cooldown runs on the real clock, so keep only the time of day
		y, m, d := time.Now().AddDate(0, 0, -3).Date()
		at := time.Date(y, m, d, sent.Hour(), sent.Minute(), 0, 0, time.Local)
		cfg, store, np := setup(t)
		_ = store.SetAccountMark(np.ID, "kick", history.AccountHave)
		if err := store.AddAccountRequest(&history.AccountRequest{ProfileID: np.ID, PlatformID: "kick", Status: "sent", SentAt: at}); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(cfg, store, np, "kick"); err == nil || !strings.Contains(err.Error(), at.Format(time.DateOnly)) {
			t.Errorf("err = %v, want the day %s", err, at.Format(time.DateOnly))
		}
	})
}
