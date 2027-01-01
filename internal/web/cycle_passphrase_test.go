// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/config"
)

// Another process may have protected the config since this one loaded it: the
// run reads the file, so it must get the passphrase anyway.
func TestCycleGetsThePassphraseWhateverTheLoadedConfigSays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	config.SetPassphrase("made-up passphrase")
	t.Cleanup(func(orig func() (string, error)) func() {
		return func() { cycleExecutable = orig; config.SetPassphrase("") }
	}(cycleExecutable))
	dir := t.TempDir()
	script, got := filepath.Join(dir, "run.sh"), filepath.Join(dir, "got")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$@\" > '"+got+".tmp'\ncat >> '"+got+".tmp'\nmv '"+got+".tmp' '"+got+"'\n"), 0o700); err != nil { //nolint:gosec // a test program
		t.Fatal(err)
	}
	cycleExecutable = func() (string, error) { return script, nil }
	s := newTestServer(t, testConfig())
	s.configPath = filepath.Join(dir, "config.yaml")
	if !s.startCycle() {
		t.Fatal("not started")
	}
	var data []byte
	for range 500 {
		if data, _ = os.ReadFile(got); len(data) > 0 { //nolint:gosec // in the test's own folder
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if want := "auto --once --config " + s.configPath + " --passphrase-stdin\nmade-up passphrase"; string(data) != want {
		t.Errorf("the run got %q, want %q", data, want)
	}
}
