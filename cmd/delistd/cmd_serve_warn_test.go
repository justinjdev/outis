// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestWarnPlainNetwork(t *testing.T) {
	for _, tc := range []struct {
		listen string
		https  bool
		want   string
	}{
		{"127.0.0.1", false, ""}, {"localhost", false, ""}, {"::1", false, ""},
		{"0.0.0.0", true, ""}, {"0.0.0.0", false, "without encryption"},
	} {
		var out bytes.Buffer
		warnPlainNetwork(&out, tc.listen, tc.https)
		if (tc.want == "") != (out.Len() == 0) || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s, https %v: %q", tc.listen, tc.https, out.String())
		}
	}
}
