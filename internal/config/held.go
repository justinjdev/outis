// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

// HeldPassphrase is the passphrase this process was given, or "". It is for
// handing it to an automatic run over a pipe, never for showing or storing.
func HeldPassphrase() string {
	unlockMu.Lock()
	defer unlockMu.Unlock()
	return unlocked
}
