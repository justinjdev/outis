// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/testenv"
)

func TestLettersCiteTheLocalDay(t *testing.T) {
	testenv.EachZone(t, func(t *testing.T, sent time.Time) {
		day := sent.Format("January 2, 2006")
		for name, c := range map[string]struct {
			days   int
			answer Answer
			byHand bool // the letter is offered, not sent
		}{
			LetterDetails: {5, phone, false}, LetterAppeal: {5, refusal, false}, LetterOverdue: {51, working, false},
			"offered appeal": {5, refusal, true},
		} {
			w := newWorld(t)
			w.now = sent.AddDate(0, 0, c.days)
			w.asked("acme", c.days)
			if c.byHand {
				w.cfg.AIReplies.Letters = nil
			}
			body := c.answer.Quote
			if body == "" {
				body = "Hello from us."
			}
			id := w.says("acme", body, time.Hour, c.answer)
			w.mustRun()
			if got := w.claude.got[0].RequestDate; got != day {
				t.Errorf("%s: Claude is told %q, want %q", name, got, day)
			}
			text := w.review(id).Draft
			if !c.byHand {
				if len(w.sender.got) != 1 {
					t.Fatalf("%s: sent %v", name, w.sender.got)
				}
				text = w.sender.got[0].Body
			}
			if !strings.Contains(text, day) {
				t.Errorf("%s does not cite %s:\n%s", name, day, text)
			}
		}
	})
}
