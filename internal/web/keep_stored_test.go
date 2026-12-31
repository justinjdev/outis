// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import "testing"

func TestKeepStored(t *testing.T) {
	for name, tc := range map[string]struct {
		typed, auth, user string
		same              bool
		want              string
	}{
		"left blank":              {"", "", "a@gmail.com", true, "saved"},
		"typed a new one":         {"new", "", "a@gmail.com", true, "new"},
		"another server":          {"", "", "a@gmail.com", false, ""},
		"another login":           {"", "", "b@gmail.com", true, ""},
		"removed Microsoft token": {"", "oauth2", "a@gmail.com", true, ""},
	} {
		f := mailForm{Username: "a@gmail.com", Password: tc.typed}
		f.keepStored(tc.user, "saved", tc.auth, tc.same)
		if f.Password != tc.want {
			t.Errorf("%s: password = %q, want %q", name, f.Password, tc.want)
		}
	}
}
