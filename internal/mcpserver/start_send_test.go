// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/smtptest"
)

func TestSendNotesTheStartFirst(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	journal := filepath.Join(filepath.Dir(s.opts.ConfigPath), "unrecorded-sends.jsonl")
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.send(context.Background(), sendInput{id, "one"}); err == nil || !strings.Contains(err.Error(), "not sent: could not note") {
		t.Fatalf("unwritable journal: %v", err)
	}
	if len(relay.Recipients()) != 0 {
		t.Fatal("sent without a note")
	}
	// nothing was attempted, so nothing needs a review before the next try
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	out, err := s.send(context.Background(), sendInput{id, "one"})
	if err != nil || out["sent"] != true {
		t.Fatalf("next try: %+v %v", out, err)
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Errorf("the stored send did not end its start: %v", err)
	}
}
