// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"testing"

	"github.com/drumandbytes/delistd/internal/smtptest"
)

// sendingCycles turns on what a cycle does not do by default.
const sendingCycles = "schedule:\n  send_requests: true\n"

func TestAutoOnlyReadsTheMailboxByDefault(t *testing.T) {
	rl := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(rl, imapInbox(t, [3]string{"privacy@acme.example", "Re: request", "We deleted your data."})))
	out, err := e.run(t, "", "auto", "--once")
	if err != nil {
		t.Fatalf("auto: %v\n%s", err, out)
	}
	mustContain(t, out, "Automatic runs only check your mailbox", "emails from data brokers")
	if n := len(rl.Data()); n != 0 {
		t.Errorf("%d letters went out", n)
	}

	none := newCLIEnv(t, relayConfig(rl, ""))
	out, err = none.run(t, "", "auto", "--once")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Nothing to do")
}
