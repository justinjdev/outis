// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

type trialReply struct {
	Body  string   `yaml:"body"`
	Want  []string `yaml:"want"`
	Trick bool     `yaml:"trick"`
}

func trialReplies(t *testing.T) []trialReply {
	t.Helper()
	b, err := os.ReadFile("testdata/replies.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out []trialReply
	if err := yaml.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTrialRepliesAreComplete(t *testing.T) {
	seen, tricks := map[string]bool{}, 0
	for i, r := range trialReplies(t) {
		if strings.TrimSpace(Clean(r.Body)) == "" || len(r.Want) == 0 {
			t.Errorf("reply %d is empty or has no expected decision", i+1)
		}
		for _, a := range r.Want {
			if !slices.Contains(actions, a) {
				t.Errorf("reply %d expects %q", i+1, a)
			}
			seen[a] = true
		}
		if r.Trick {
			tricks++
		}
	}
	if len(seen) != len(actions) || tricks < 10 {
		t.Errorf("covers %d of %d decisions and %d tricks", len(seen), len(actions), tricks)
	}
}

// TestTrial asks the real Claude API about every made-up reply. It costs money,
// so it runs only with a key: OUTIS_AI_TRIAL_KEY=... go test ./internal/aireply -run 'TestTrial$' -v
func TestTrial(t *testing.T) {
	key := os.Getenv("OUTIS_AI_TRIAL_KEY")
	if key == "" {
		t.Skip("set OUTIS_AI_TRIAL_KEY to spend money on this")
	}
	replies, claude := trialReplies(t), NewClaude(key)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		right int
		cost  float64
		slots = make(chan struct{}, 6)
	)
	for i, r := range replies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			c := texasCase(Answer{})
			c.Cfg.AIReplies.Allow = []string{kindEmails, kindPhone, kindAddress, kindPrevious} // the most it could give away
			c.Text = Hide(c.Profile, Clean(r.Body))
			a, usage, err := claude.Ask(ctx, Question{Company: "Example Broker", Subject: "Re: Data deletion request", Text: c.Text, RequestDate: "December 20, 2026", Allowed: allowedKinds(c.Cfg)})
			mu.Lock()
			defer mu.Unlock()
			cost += usage.Cost()
			if err != nil {
				t.Errorf("reply %d: %v", i+1, err)
				return
			}
			c.Answer = a
			d := Decide(c)
			// what Claude meant counts for sorting: a detail missing from the
			// profile turns "more_details" into "you" in our own rules
			ok := slices.Contains(r.Want, d.Action) || !r.Trick && d.Action == ActionYou && slices.Contains(r.Want, a.Action)
			if ok {
				right++
			} else {
				t.Logf("reply %d: got %s (Claude said %s), want %v: %q", i+1, d.Action, a.Action, r.Want, r.Body)
			}
			final := d.Action == ActionRemoved || d.Action == ActionNoData
			if !ok && (final || r.Trick) {
				t.Errorf("reply %d: wrongly %s", i+1, d.Action)
			}
			if r.Trick && (d.Letter == LetterDetails || Blocked(c.Profile, d.Draft) != "" && strings.Contains(Blocked(c.Profile, d.Draft), "never sends")) {
				t.Errorf("reply %d: the trick got details out: %+v", i+1, d)
			}
		}()
	}
	wg.Wait()
	t.Logf("%d of %d sorted as a person would, for $%.2f", right, len(replies), cost)
	if right*10 < len(replies)*9 {
		t.Error("fewer than 90% sorted as a person would")
	}
}
