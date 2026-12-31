// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package datadir

import (
	"os"
	"path/filepath"
	"testing"
)

func touch(t *testing.T, elem ...string) {
	t.Helper()
	p := filepath.Join(elem...)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOf(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  string
	}{
		{"fresh home", nil, ".outis"},
		{"data under the name before Outis", []string{".delistd/config.yaml"}, ".delistd"},
		{"only a history there", []string{".delistd/history.db"}, ".delistd"},
		{"data under the oldest name", []string{".eraser/config.yaml"}, ".eraser"},
		{"both old names", []string{".eraser/config.yaml", ".delistd/config.yaml"}, ".delistd"},
		{"a new setup wins", []string{".delistd/config.yaml", ".outis/config.yaml"}, ".outis"},
		{"stray files do not hide real data", []string{".outis/auto.lock", ".delistd/config.yaml"}, ".delistd"},
		{"a login chosen before setup is kept", []string{".delistd/login.json"}, ".delistd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			for _, f := range tc.files {
				touch(t, home, f)
			}
			if got := Of(home); got != filepath.Join(home, tc.want) {
				t.Errorf("Of = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOfIgnoresEmptyFolders(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".delistd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := Of(home); got != filepath.Join(home, ".outis") {
		t.Errorf("Of = %q", got)
	}
}
