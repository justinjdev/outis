// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
)

func TestOverviewTellsOfANewVersion(t *testing.T) {
	s := testService(t)
	old := Version
	Version = "0.4.0"
	t.Cleanup(func() { Version = old })
	overview := func() overviewOut {
		return callOverview[overviewOut](t, "get_overview", overviewInput{}, s.overview)
	}
	if o := overview(); o.NewVersion != "" {
		t.Fatalf("new version %q before any check", o.NewVersion)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(s.opts.ConfigPath), "release-check.json"), []byte(`{"version":"0.5.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := overview(); o.NewVersion != "0.5.0" || !strings.Contains(strings.Join(o.Next, " "), "Outis 0.5.0 is out, and this is 0.4.0") {
		t.Errorf("new version %q, next %q", o.NewVersion, o.Next)
	}
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Options.NoUpdateCheck = true
	if err := config.Save(s.opts.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	if o := overview(); o.NewVersion != "" {
		t.Errorf("new version %q while switched off", o.NewVersion)
	}
}
