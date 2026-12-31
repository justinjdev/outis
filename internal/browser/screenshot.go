// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"

	"github.com/chromedp/chromedp"
)

// takeScreenshot saves the whole page as a PNG and returns the file name.
func (b *Browser) takeScreenshot(ctx context.Context) (string, error) {
	img, err := chromedp.Run(ctx, chromedp.FullScreenshot(100)) // anything lower is a JPEG
	if err != nil {
		return "", err
	}
	// owner-only: a screenshot can hold personal data typed mid-fill
	if err := os.MkdirAll(b.config.ScreenshotDir, 0o700); err != nil {
		return "", err
	}
	name := "mcp_" + rand.Text() + ".png"
	if err := os.WriteFile(filepath.Join(b.config.ScreenshotDir, name), img, 0o600); err != nil {
		return "", err
	}
	return name, nil
}
