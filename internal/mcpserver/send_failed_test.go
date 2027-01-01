// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/smtptest"
)

func TestSendEmailThatCannotBeWrittenIsNotClaimed(t *testing.T) {
	relay := smtptest.Start(t)
	s := smtpService(t, relay)
	id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one"}})
	was := s.active.Config.Options.Template
	s.active.Config.Options.Template = "no-such-letter"
	if _, err := s.send(context.Background(), sendInput{id, "one"}); err == nil || !strings.Contains(err.Error(), "render") {
		t.Fatalf("a letter that can't be written: %v", err)
	}
	if tries, err := s.store.GetAutomationAttempts("alice", "send:one"); err != nil || len(tries) != 0 {
		t.Errorf("the next try is blocked by %+v, %v", tries, err)
	}
	s.active.Config.Options.Template = was
	if out, err := s.send(context.Background(), sendInput{id, "one"}); err != nil || out["sent"] != true {
		t.Errorf("next try: %+v, %v", out, err)
	}
}
