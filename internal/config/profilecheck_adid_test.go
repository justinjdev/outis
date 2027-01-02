// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"testing"
	"time"
)

func TestParseAdvertisingIDs(t *testing.T) {
	const id = "6d9f1f2e-7c34-4b4e-9a53-0c1f2d3e4a5b"
	got, err := ParseAdvertisingIDs("phone="+id+"\n tablet : 11111111222233334444555555555555 \n\n", "\n")
	if err != nil || len(got) != 2 || got[0].Label != "phone" || got[1].Label != "tablet" {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, bad := range []string{"no-label-here", "phone=not-a-uuid", "phone=" + id + ", phone=" + id, "=" + id} {
		if _, err := ParseAdvertisingIDs(bad, ","); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAdvertisingIDLimits(t *testing.T) {
	const id = "6d9f1f2e-7c34-4b4e-9a53-0c1f2d3e4a5b"
	var many []AdvertisingID
	for i := 0; i < 11; i++ {
		many = append(many, AdvertisingID{Label: string(rune('a' + i)), ID: id})
	}
	if checkAdvertisingIDs(many) == "" {
		t.Error("eleven IDs accepted")
	}
	long := AdvertisingID{Label: "a-label-that-is-much-too-long-for-a-device-name", ID: id}
	if checkAdvertisingIDs([]AdvertisingID{long}) == "" {
		t.Error("over-long label accepted")
	}
	if errs := ValidateProfileFields(Profile{AdvertisingIDs: []AdvertisingID{{Label: "x", ID: "nope"}}}, time.Now()); errs["advertising_ids"] == "" {
		t.Error("ValidateProfileFields skips advertising_ids")
	}
}

// Someone copies the bare ID from the phone.
func TestAdvertisingIDWithoutALabel(t *testing.T) {
	const a, b = "6d9f1f2e-7c34-4b4e-9a53-0c1f2d3e4a5b", "7D9F1F2E-7C34-4B4E-9A53-0C1F2D3E4A5B"
	got, err := ParseAdvertisingIDs(a+"\n"+b, "\n")
	if err != nil || len(got) != 2 || got[0] != (AdvertisingID{"phone", a}) || got[1] != (AdvertisingID{"phone 2", b}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := ParseAdvertisingIDs("00000000-0000-0000-0000-000000000000", "\n"); err == nil {
		t.Errorf("took the ID of a phone without one: %v", got)
	}
}
