// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package env reads Outis's environment variables. An install made when the
// program was still called Delistd sets DELISTD_ names, so those still count.
package env

import "os"

// Lookup returns OUTIS_<name>, else DELISTD_<name>.
func Lookup(name string) (string, bool) {
	if v, ok := os.LookupEnv("OUTIS_" + name); ok {
		return v, true
	}
	return os.LookupEnv("DELISTD_" + name)
}

// Get is Lookup without saying whether the variable was set.
func Get(name string) string {
	v, _ := Lookup(name)
	return v
}
