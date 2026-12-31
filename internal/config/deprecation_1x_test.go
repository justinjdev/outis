// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"strings"
	"testing"
)

func TestLoadSaysOnceThatItUpgradedA1xConfig(t *testing.T) {
	old1x := "profile:\n  first_name: A\n  last_name: B\n  email: a@b.co\n  country: DE\n"
	p := writeCfg(t, old1x)
	out := stderrOf(t, func() { _, _ = Load(p) })
	if !strings.Contains(out, "Upgraded") {
		t.Errorf("an upgrade should be mentioned:\n%s", out)
	}
	if out := stderrOf(t, func() { _, _ = Load(p) }); strings.Contains(out, "1.x") {
		t.Errorf("current config must not warn:\n%s", out)
	}
	// read-only load (no password decrypt) leaves the file 1.x
	p = writeCfg(t, old1x)
	if out := stderrOf(t, func() { _, _ = LoadWithoutPasswords(p) }); out != "" {
		t.Errorf("a read-only load has nothing to say:\n%s", out)
	}
	if out := stderrOf(t, func() { _, _ = Load(writeCfg(t, depProfile)) }); strings.Contains(out, "1.x") {
		t.Errorf("current config must not warn:\n%s", out)
	}
}
