// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"fmt"

	"github.com/justinjdev/outis/internal/schedule"
)

// Hold makes sure no send or automatic run, in this process or another, shares
// the mailbox until release is called. While one is under way it is a Busy
// refusal.
func (e *Env) Hold(profileID string) (release func(), err error) {
	release, locked, err := schedule.TryLock(e.DataDir)
	if err != nil {
		return nil, fmt.Errorf("could not check for a running send: %w", err)
	}
	if locked && (e.Busy == nil || !e.Busy(profileID)) {
		return release, nil
	}
	if locked {
		release()
	}
	return nil, Refusal{Busy, "A send is running right now. Try again once it finishes."}
}
