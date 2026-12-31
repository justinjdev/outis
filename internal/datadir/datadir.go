// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package datadir resolves where Outis keeps config.yaml, history.db and
// friends.
package datadir

import (
	"os"
	"path/filepath"
)

// names are the data folder's name now and under the program's earlier names.
var names = []string{".outis", ".delistd", ".eraser"}

// Of returns ~/.outis, unless the data is still in a folder an earlier version
// made. That folder is then used where it is and never moved: a running
// server, an installed schedule or a mounted volume may point at it.
func Of(home string) string {
	for _, holdsData := range []func(string) bool{isSetUp, hasFiles} {
		for _, n := range names {
			if dir := filepath.Join(home, n); holdsData(dir) {
				return dir
			}
		}
	}
	return filepath.Join(home, names[0])
}

func isSetUp(dir string) bool {
	for _, f := range []string{"config.yaml", "history.db"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// hasFiles catches a folder used before setup finished, such as one that only
// holds the web login.
func hasFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}
