// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package env

import "testing"

func TestNewNameWinsAndOldNameStillWorks(t *testing.T) {
	t.Setenv("DELISTD_X_TEST", "old")
	if got := Get("X_TEST"); got != "old" {
		t.Errorf("old name: %q", got)
	}
	t.Setenv("OUTIS_X_TEST", "")
	if got, ok := Lookup("X_TEST"); got != "" || !ok {
		t.Errorf("an empty new name must win: %q %v", got, ok)
	}
	t.Setenv("OUTIS_X_TEST", "new")
	if got := Get("X_TEST"); got != "new" {
		t.Errorf("new name: %q", got)
	}
}
