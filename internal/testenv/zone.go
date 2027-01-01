// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package testenv

import (
	"testing"
	"time"
)

// EachZone runs f with the computer's time zone set to one west and one east of
// UTC. sent is a day that is another one in UTC: an evening in the west, a
// morning in the east, in a winter whose clocks change before a 45-day deadline.
func EachZone(t *testing.T, f func(t *testing.T, sent time.Time)) {
	t.Helper()
	for name, hour := range map[string]int{"America/Chicago": 23, "Asia/Tokyo": 7} {
		t.Run(name, func(t *testing.T) {
			loc, err := time.LoadLocation(name)
			if err != nil {
				t.Fatal(err)
			}
			old := time.Local
			t.Cleanup(func() { time.Local = old })
			time.Local = loc
			f(t, time.Date(2026, 2, 10, hour, 30, 0, 0, loc))
		})
	}
}
