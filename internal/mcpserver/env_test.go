// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"os"
	"testing"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/schedule"
)

func TestEnvUsesThisServersProfileAndSends(t *testing.T) {
	s := testService(t)
	e, p, err := s.env()
	if err != nil || p.ID != "alice" || e.Cfg == nil || e.By != s.actor() {
		t.Fatalf("profile %q, by %q, %v", p.ID, e.By, err)
	}
	job, _ := s.jobs.CreateIfNoActive(1, "alice")
	if _, err := e.Hold("alice"); !isRefusal(err, actions.Busy) {
		t.Errorf("held the mailbox during its own send: %v", err)
	}
	job.Complete()
	release, err := e.Hold("alice")
	if err != nil {
		t.Fatal(err)
	}
	release()

	if err := os.Remove(s.opts.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if e, p, err = s.env(); err != nil || e.Cfg != nil || p.ID != "" {
		t.Errorf("without a config: %v, profile %q", err, p.ID)
	}
}

func TestDemoNeverReachesTheComputersScheduler(t *testing.T) {
	s, cleanup, err := NewDemo(true, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	defer func() { _ = s.Close() }()
	e, _, err := s.env()
	if err != nil {
		t.Fatal(err)
	}
	if e.OS.Installed() || e.OS.Install(schedule.Job{}) == nil || e.OS.Remove() == nil {
		t.Error("the demo can change the computer's scheduler")
	}
}

func isRefusal(err error, kind actions.RefusalKind) bool {
	r, ok := err.(actions.Refusal)
	return ok && r.Kind == kind
}
