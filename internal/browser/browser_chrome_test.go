// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/justinjdev/outis/internal/testenv"
)

// Ubuntu 24.04 runners can't give Chrome its sandbox; pages are local fixtures.
func init() {
	if path := testenv.ChromePath(); path != "" {
		extraAllocatorOptions = append(extraAllocatorOptions, chromedp.ExecPath(path))
	}
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		extraAllocatorOptions = append(extraAllocatorOptions, chromedp.NoSandbox)
	}
}

// requireChrome returns a Browser with Chrome running, and skips the test when
// no browser can start.
func requireChrome(t *testing.T) *Browser {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Headless = true
	cfg.Timeout = 15 * time.Second
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		// a shared runner, and on windows-11-arm Chrome is slow enough to miss 15s per operation
		cfg.Timeout = 60 * time.Second
	}

	b := New(cfg)
	startOrSkip(t, b)
	return b
}

// startOrSkip starts b's Chrome. On GitHub's runners, which ship Chrome, a
// launch that fails is tried again (macOS sometimes kills the first one) and
// then fails the test: a missing browser there is a broken setup, not a reason
// to skip.
func startOrSkip(t *testing.T, b *Browser) {
	t.Helper()
	ci := os.Getenv("GITHUB_ACTIONS") == "true"
	err := b.start()
	for attempt := 1; ci && err != nil && attempt < 3; attempt++ {
		t.Logf("Chrome start attempt %d: %v", attempt, err)
		b.restartChrome()
		err = b.start()
	}
	if err == nil {
		return
	}
	b.Close()
	if ci {
		t.Fatalf("Chrome unavailable in CI: %v", err)
	}
	t.Skipf("no usable Chrome/Chromium binary in this environment, skipping: %v", err)
}

// One page per detector branch, plus a clean page, so the single detection
// script keeps each check and its order.
func TestDetectCaptcha(t *testing.T) {
	b := requireChrome(t)
	defer b.Close()

	cases := []struct{ name, body, want string }{
		{"none", `<form><input name="email"></form>`, ""},
		{"recaptcha v2", `<div class="g-recaptcha" data-sitekey="x"></div>`, CaptchaTypeRecaptchaV2},
		{"recaptcha v3", `<script src="about:blank?recaptcha&render=abc"></script>`, CaptchaTypeRecaptchaV3},
		{"recaptcha v3 with grecaptcha", `<script>var grecaptcha={}</script><script src="about:blank?recaptcha&render=abc"></script>`, CaptchaTypeRecaptchaV3},
		{"recaptcha explicit render", `<script>var grecaptcha={}</script><script src="about:blank?recaptcha&render=explicit"></script>`, CaptchaTypeRecaptchaV2},
		{"hcaptcha", `<div class="h-captcha"></div>`, CaptchaTypeHCaptcha},
		{"hcaptcha with sitekey", `<div class="h-captcha" data-sitekey="x"></div>`, CaptchaTypeHCaptcha},
		{"turnstile", `<div class="cf-turnstile"></div>`, CaptchaTypeTurnstile},
		{"turnstile with sitekey", `<div class="cf-turnstile" data-sitekey="x"></div>`, CaptchaTypeTurnstile},
		{"funcaptcha", `<div id="FunCaptcha"></div>`, CaptchaTypeFunCaptcha},
		{"cloudflare", `<title>Just a moment...</title><p>checking</p>`, CaptchaTypeCloudflare},
		{"text captcha", `<p>Enter the code shown</p><input name="captcha_answer">`, CaptchaTypeTextCaptcha},
		{"image captcha", `<img src="/captcha.png" alt="x">`, CaptchaTypeImageCaptcha},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(b.ctx, b.config.Timeout)
			defer cancel()
			if err := chromedp.Do(ctx, chromedp.Navigate("data:text/html,<html><head></head><body>"+tc.body+"</body></html>")); err != nil {
				t.Fatalf("navigate: %v", err)
			}
			got, err := chromedp.Run(ctx, chromedp.Evaluate[string](detectCaptchaJS))
			if err != nil {
				t.Fatalf("detecting a CAPTCHA: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
