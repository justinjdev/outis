// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import "testing"

func TestCaptchaBlocks(t *testing.T) {
	for kind, want := range map[string]bool{
		"": false, CaptchaTypeRecaptchaV3: false, // nothing to do for a person
		CaptchaTypeRecaptchaV2: true, CaptchaTypeHCaptcha: true, CaptchaTypeTurnstile: true,
		CaptchaTypeFunCaptcha: true, CaptchaTypeCloudflare: true, CaptchaTypeUnknown: true,
	} {
		if got := captchaBlocks(kind); got != want {
			t.Errorf("captchaBlocks(%q) = %v, want %v", kind, got, want)
		}
	}
}
