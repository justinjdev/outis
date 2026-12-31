// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/smtptest"
)

const texanBrokers = `brokers:
  - {id: acme, name: Acme Data, email: privacy@acme.example, region: us, category: marketing}
  - {id: globex, name: Globex, email: dpo@globex.example, region: us, category: financial-b2b}
  - {id: initech, name: Initech, email: dpo@initech.example, region: us, category: marketing}
  - {id: whitepages, name: Whitepages, email: privacy@whitepages.example, region: us, category: people-search}
`

func texans(t *testing.T, rl *smtptest.Relay, schedule string) *cliEnv {
	t.Helper()
	cfg := strings.Replace(relayConfig(rl, schedule), "    country: Latvia\n", `    country: US
    state: TX
    city: Sampleville
    phone: 555-0100
  - id: spouse
    first_name: John
    last_name: Doe
    email: john@example.com
    country: US
    state: TX
`, 1)
	e := newCLIEnv(t, strings.Replace(cfg, "template: gdpr", "template: tdpsa", 1))
	if err := os.WriteFile(e.brokersPath, []byte(texanBrokers), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *cliEnv) cycle(t *testing.T) string {
	t.Helper()
	out, err := e.run(t, "", "auto", "--once")
	if err != nil {
		t.Fatalf("auto: %v\n%s", err, out)
	}
	return out
}

// An approval on the Letters page is one person's, and never covers the
// people-search operators: their letters are read one by one.
func TestAutoWritesOnlyForWhoApproved(t *testing.T) {
	rl := smtptest.Start(t)
	texans(t, rl, "schedule:\n  all_brokers: [default]\n").cycle(t)
	got := rl.Recipients()
	slices.Sort(got)
	if !slices.Equal(got, []string{"dpo@globex.example", "dpo@initech.example", "privacy@acme.example"}) {
		t.Errorf("recipients = %v", got)
	}
	for _, m := range rl.Data() {
		if !strings.Contains(m, "Jane Doe") || strings.Contains(m, "John") {
			t.Error("a letter went out for someone who did not approve it")
		}
		if !strings.Contains(m, "Sampleville") || strings.Contains(m, "555-0100") {
			t.Error("the letter does not carry the area only")
		}
	}
}

func TestAutoStopsAtItsDailyLimit(t *testing.T) {
	rl := smtptest.Start(t)
	e := texans(t, rl, "schedule:\n  all_brokers: [default]\n  daily_limit: 2\n")
	// both people use one mailbox, so a cycle gives each a half; two make the day
	for i, want := range []int{1, 2, 2} {
		out := e.cycle(t)
		if n := len(rl.Recipients()); n != want {
			t.Errorf("after cycle %d: %d emails, want %d\n%s", i+1, n, want, out)
		}
	}
}
