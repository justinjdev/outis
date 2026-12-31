// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"testing"

	"github.com/drumandbytes/delistd/internal/browser"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/playbook"
)

type stubPlaybooks struct {
	result  browser.PlaybookResult
	err     error
	submits []bool
}

func (s *stubPlaybooks) RunPlaybook(_ playbook.Playbook, _ string, submit bool) (*browser.PlaybookResult, error) {
	s.submits = append(s.submits, submit)
	if s.err != nil {
		return nil, s.err
	}
	return &s.result, nil
}
func (s *stubPlaybooks) Close() {}

const texasConfig = `profiles:
  - id: default
    first_name: Jane
    last_name: Sample
    email: jane@example.com
    city: Austin
    state: TX
options:
  template: tdpsa
`

func stubPlaybookRun(t *testing.T, stub *stubPlaybooks) {
	t.Helper()
	orig := newPlaybookBrowser
	t.Cleanup(func() { newPlaybookBrowser = orig })
	newPlaybookBrowser = func(cfg browser.BrowserConfig, _ *config.Profile) (playbookBrowser, error) {
		if cfg.UserAgent != "" {
			t.Errorf("user agent set to %q", cfg.UserAgent)
		}
		return stub, nil
	}
}

func (e *cliEnv) sent(t *testing.T) []history.Record {
	t.Helper()
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	all, err := store.GetRecentRequests("default", 10)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func (e *cliEnv) stage(t *testing.T) history.PipelineStatus {
	t.Helper()
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	latest, err := store.LatestRequests("default")
	if err != nil || len(latest) != 1 {
		t.Fatalf("latest = %+v, %v", latest, err)
	}
	return latest[0].PipelineStatus
}

func TestPlaybookListsWhatCanRun(t *testing.T) {
	e := newCLIEnv(t, texasConfig)
	out, err := e.run(t, "", "playbook")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "411.com: can run", "americaphonebook.com: needs your listing")
}

func TestPlaybookDryRunShowsTheFieldsAndRecordsNothing(t *testing.T) {
	stub := &stubPlaybooks{result: browser.PlaybookResult{Outcome: browser.PlaybookReady,
		Fields: []browser.PlaybookField{{Name: "subject", Value: "Remove me"}}}}
	stubPlaybookRun(t, stub)
	e := newCLIEnv(t, texasConfig)
	out, err := e.run(t, "", "playbook", "411.com")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "subject: Remove me", "Nothing was submitted")
	if len(stub.submits) != 1 || stub.submits[0] {
		t.Errorf("submit = %v", stub.submits)
	}
	if got := e.sent(t); len(got) != 0 {
		t.Errorf("history = %+v", got)
	}
}

func TestPlaybookSubmitIsRecordedAndNotRepeated(t *testing.T) {
	for outcome, want := range map[browser.PlaybookOutcome]history.Status{
		browser.PlaybookSubmitted:  history.StatusSent,
		browser.PlaybookUnverified: history.StatusUnconfirmed,
	} {
		t.Run(string(outcome), func(t *testing.T) {
			stub := &stubPlaybooks{result: browser.PlaybookResult{Outcome: outcome}}
			stubPlaybookRun(t, stub)
			e := newCLIEnv(t, texasConfig)
			if _, err := e.run(t, "", "playbook", "411.com", "--submit"); err != nil {
				t.Fatal(err)
			}
			got := e.sent(t)
			if len(got) != 1 || got[0].Status != want || got[0].BrokerID != "whitepages" || got[0].SentMethod != "form" {
				t.Fatalf("history = %+v", got)
			}
			// a follow-up letter goes only to requests still at the email stage
			if want == history.StatusSent && e.stage(t) != history.PipelineFormFilled {
				t.Errorf("stage = %q", e.stage(t))
			}
			if _, err := e.run(t, "", "playbook", "411.com", "--submit"); err == nil {
				t.Error("a second submit straight after was allowed")
			}
			if len(stub.submits) != 1 {
				t.Errorf("ran %d times, want 1", len(stub.submits))
			}
		})
	}
}

func TestPlaybookNothingSentIsAnErrorAndNotRecorded(t *testing.T) {
	for name, stub := range map[string]*stubPlaybooks{
		"blocked": {result: browser.PlaybookResult{Outcome: browser.PlaybookBlocked, Detail: "Turnstile"}},
		"failed":  {err: errors.New("the form changed")},
	} {
		t.Run(name, func(t *testing.T) {
			stubPlaybookRun(t, stub)
			e := newCLIEnv(t, texasConfig)
			if _, err := e.run(t, "", "playbook", "411.com", "--submit"); err == nil {
				t.Error("no error")
			}
			if got := e.sent(t); len(got) != 0 {
				t.Errorf("history = %+v", got)
			}
		})
	}
}

func TestPlaybookSubmitHonoursDryRunOption(t *testing.T) {
	stub := &stubPlaybooks{}
	stubPlaybookRun(t, stub)
	e := newCLIEnv(t, texasConfig+"  dry_run: true\n")
	if _, err := e.run(t, "", "playbook", "411.com", "--submit"); err == nil || len(stub.submits) != 0 {
		t.Errorf("err = %v, runs = %d", err, len(stub.submits))
	}
}

func TestPlaybookUnknownSite(t *testing.T) {
	e := newCLIEnv(t, texasConfig)
	if _, err := e.run(t, "", "playbook", "nope.example"); err == nil {
		t.Error("no error")
	}
}
