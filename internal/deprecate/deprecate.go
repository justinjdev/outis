// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package deprecate prints notices about settings that probably do not do what
// the person meant, at most once per process.
package deprecate

import (
	"fmt"
	"io"
	"strings"
	"sync"
)

var (
	mu   sync.Mutex
	seen = map[string]bool{}
)

// Warn writes "NOTE: msg" to w the first time key is seen in this process.
func Warn(w io.Writer, key, msg string) {
	mu.Lock()
	defer mu.Unlock()
	if seen[key] {
		return
	}
	seen[key] = true
	_, _ = fmt.Fprintln(w, "NOTE:", msg)
}

// Reset forgets what was printed (tests).
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	clear(seen)
}

// GlobalWithOthers reports a region list that has "global" next to another
// region: [global] alone or a list without it is fine.
func GlobalWithOthers(regions []string) bool {
	hasGlobal, others := false, false
	for _, r := range regions {
		if strings.EqualFold(strings.TrimSpace(r), "global") {
			hasGlobal = true
		} else if strings.TrimSpace(r) != "" {
			others = true
		}
	}
	return hasGlobal && others
}

// CheckRegions warns once when regions mixes "global" with others.
func CheckRegions(w io.Writer, regions []string) {
	if GlobalWithOthers(regions) {
		Warn(w, "global-regions", GlobalRegions)
	}
}

// GlobalRegions: region list mixing "global" with others.
const GlobalRegions = "The region list in Settings has \"global\" together with other regions, which reaches every broker. Remove \"global\" if you meant only the others: brokers that work worldwide are included for any region."
