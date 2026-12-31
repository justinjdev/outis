// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/smtptest"
)

func operatorsEnv(t *testing.T, state, template, extra string) (*cliEnv, *smtptest.Relay) {
	t.Helper()
	rl := smtptest.Start(t)
	cfg := strings.Replace(relayConfig(rl, extra), "country: Latvia", "country: US\n    state: "+state, 1)
	e := newCLIEnv(t, strings.Replace(cfg, "template: gdpr", "template: "+template, 1))
	list := testBrokersYAML
	for _, id := range broker.OperatorIDs {
		list += fmt.Sprintf("\n  - {id: %s, name: %s Inc, email: privacy@%s.example, website: https://%s.example, region: us, category: people-search}", id, id, id, id)
	}
	if err := os.WriteFile(e.brokersPath, []byte(list+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return e, rl
}

func TestOperatorsSendsWhatWasShownOnceApproved(t *testing.T) {
	e, rl := operatorsEnv(t, "TX", "tdpsa", "")
	out, err := e.run(t, lines("send"), "operators")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Dear whitepages Inc privacy team,", "To: privacy@whitepages.example", "- Name: Jane Doe", "Complete: 11 sent")
	got := rl.Recipients()
	if len(got) != len(broker.OperatorIDs) {
		t.Fatalf("recipients = %v", got)
	}
	for _, id := range broker.OperatorIDs {
		if !slices.Contains(got, "privacy@"+id+".example") {
			t.Errorf("no letter to %s in %v", id, got)
		}
	}

	out, err = e.run(t, lines("send"), "operators")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Nothing to send")
	if n := len(rl.Recipients()); n != len(broker.OperatorIDs) {
		t.Errorf("a second run sent more: %d", n)
	}
}

func TestOperatorsSendsNothingWithoutApproval(t *testing.T) {
	for name, answer := range map[string]string{"enter": lines(""), "y": lines("y"), "no": lines("no"), "nobody there": ""} {
		t.Run(name, func(t *testing.T) {
			e, rl := operatorsEnv(t, "TX", "tdpsa", "")
			out, err := e.run(t, answer, "operators")
			if err != nil {
				t.Fatal(err)
			}
			mustContain(t, out, "Nothing was sent")
			if got := rl.Recipients(); len(got) != 0 {
				t.Errorf("sent to %v", got)
			}
			if total, _, _ := stats(t, e, "default"); total != 0 {
				t.Errorf("%d history rows", total)
			}
		})
	}
}

func TestOperatorsDryRunShowsEveryLetterAndNeverAsks(t *testing.T) {
	e, rl := operatorsEnv(t, "TX", "tdpsa", "")
	out, err := e.run(t, lines("send"), "operators", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "Texas Business and Commerce Code"); n != len(broker.OperatorIDs) {
		t.Errorf("%d letters shown, want %d", n, len(broker.OperatorIDs))
	}
	if len(rl.Recipients()) != 0 || strings.Contains(out, "Type") {
		t.Errorf("dry run sent %v or asked", rl.Recipients())
	}
}

func TestOperatorsExclude(t *testing.T) {
	e, rl := operatorsEnv(t, "TX", "tdpsa", "")
	if _, err := e.run(t, lines("send"), "operators", "--exclude", "infopay"); err != nil {
		t.Fatal(err)
	}
	if got := rl.Recipients(); len(got) != len(broker.OperatorIDs)-1 || slices.Contains(got, "privacy@infopay.example") {
		t.Errorf("recipients = %v", got)
	}
}

func TestOperatorsRefusesTheWrongLetterForATexan(t *testing.T) {
	for _, state := range []string{"TX", "Texas"} {
		e, rl := operatorsEnv(t, state, "ccpa", "")
		if _, err := e.run(t, lines("send"), "operators"); err == nil || !strings.Contains(err.Error(), "tdpsa") {
			t.Errorf("%s: err = %v", state, err)
		}
		if len(rl.Recipients()) != 0 {
			t.Error("sent anyway")
		}
	}
}

// A list fetched by `delistd update` lacks our addresses and site groups, so
// without --brokers the command must use the one built into the binary.
func TestOperatorsUsesTheBuiltInList(t *testing.T) {
	e := newCLIEnv(t, texasConfig+"  send_mode: manual\n")
	dir := e.home + "/.delistd"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/brokers.yaml", []byte(testBrokersYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runCLI(t, "", "--config", e.cfgPath, "operators", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "To: support@truepeoplesearch.com", "To: privacyrequest@whitepages.com", "To: support@fastpeoplesearch.com", "usphonebook.com")
	if n := strings.Count(out, "\nTo: "); n != len(broker.OperatorIDs) {
		t.Errorf("%d letters, want %d", n, len(broker.OperatorIDs))
	}
}

func TestOperatorsListIsOnlyForThatCommand(t *testing.T) {
	e, _ := operatorsEnv(t, "TX", "tdpsa", "")
	if _, err := e.run(t, "", "operators", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	out, err := e.run(t, "", "send", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Acme Data", "Would send")
}
