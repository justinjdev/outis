// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package browser

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestScreenshotsArePNGsWithTheirOwnNames(t *testing.T) {
	b := requireChrome(t)
	defer b.Close()
	b.config.ScreenshotDir = t.TempDir()
	seen := map[string]bool{}
	for range 2 {
		name, err := b.takeScreenshot(b.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if seen[name] || filepath.Ext(name) != ".png" {
			t.Errorf("name %q, already used: %v", name, seen[name])
		}
		seen[name] = true
		data, err := os.ReadFile(filepath.Join(b.config.ScreenshotDir, name))
		if err != nil || !bytes.HasPrefix(data, []byte("\x89PNG")) {
			t.Errorf("%q is not a PNG (%v)", name, err)
		}
	}
}
