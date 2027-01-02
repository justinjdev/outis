// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNeedsCountry(t *testing.T) {
	for _, c := range []struct {
		country, state, template string
		noLocal, want            bool
	}{
		{"", "", "", false, true}, {"", "", "gdpr", false, true}, {"Atlantis", "", "", false, true},
		{"", "Florida", "", false, true}, // no law of its own, so the state says nothing
		{"", "Texas", "", false, false}, {"US", "", "", false, false}, {"DE", "", "", false, false},
		{"", "", "generic", false, false}, {"", "", "custom", false, false}, {"", "", "gdpr", true, false},
	} {
		cfg := &Config{Options: Options{Template: c.template, NoLocalLaw: c.noLocal}}
		if got := cfg.NeedsCountry(Profile{Country: c.country, State: c.state}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestNeedsState(t *testing.T) {
	for _, c := range []struct {
		country, state, template string
		noLocal, want            bool
	}{
		{"US", "", "", false, true}, {"US", " ", "gdpr", false, true},
		{"US", "Ohio", "", false, false}, {"", "Texas", "", false, false}, {"DE", "", "", false, false}, {"", "", "", false, false},
		{"US", "", "custom", false, false}, {"US", "", "", true, false},
	} {
		cfg := &Config{Options: Options{Template: c.template, NoLocalLaw: c.noLocal}}
		if got := cfg.NeedsState(Profile{Country: c.country, State: c.state}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestLoadFillsTheCountryFromTheState(t *testing.T) {
	for state, want := range map[string]string{"Texas": "US", "tx": "US", "Bavaria": "", "": ""} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("profiles:\n  - id: default\n    first_name: A\n    last_name: B\n    email: a@b.example\n    state: \""+state+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Profiles[0].Country; got != want {
			t.Errorf("%q: country %q, want %q", state, got, want)
		}
		if saved, err := os.ReadFile(path); err != nil || strings.Contains(string(saved), "country: US") != (want != "") {
			t.Errorf("%q: file says %s (%v)", state, saved, err)
		}
	}
}
