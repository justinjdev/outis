// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package browser lets an assistant work through one broker's form in Chrome,
// one step at a time, and opens confirmation links without a browser.
package browser

import "time"

type BrowserConfig struct {
	ExecutablePath string // Chrome or Chromium to launch instead of the one chromedp finds
	RemoteURL      string // attach to a running Chrome's DevTools endpoint instead of launching one; defaults to $OUTIS_CHROME_URL
	Headless       bool
	Timeout        time.Duration
	ScreenshotDir  string
	WindowWidth    int
	WindowHeight   int
}

// DefaultConfig is headless with a one-minute limit per page (many broker
// sites are slow) and a desktop-sized window.
func DefaultConfig() BrowserConfig {
	return BrowserConfig{
		Headless:     true,
		Timeout:      60 * time.Second,
		WindowWidth:  1920,
		WindowHeight: 1080,
	}
}
