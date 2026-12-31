// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/smtptest"
)

// Automatic runs read the mailbox. Emailing the broker list is a choice of its
// own, and the card says how many companies that is.
func TestAutomationEmailsTheListOnlyWhenChosen(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	// 12 companies, two profiles
	card := func() string {
		_, after, _ := strings.Cut(do(t, s, http.MethodGet, "/settings", false).Body.String(), `name="automation_task"`)
		return after
	}
	if got := card(); !strings.Contains(got, `value="mailbox" selected`) || !strings.Contains(got, "would send 24 emails") {
		t.Errorf("mailbox only is not the default, or the count is missing: %.900s", got)
	}

	// mailbox only sends no letters, so nothing has to be confirmed first
	post(t, s, "/settings/automation", url.Values{"action": {"enable"}})
	if !s.getConfig().Schedule.Enabled {
		t.Fatal("mailbox checks could not be turned on before a first letter")
	}

	send := url.Values{"action": {"interval"}, "interval_hours": {"6"}, "automation_task": {"send"}}
	if body := post(t, s, "/settings/automation", send).Body.String(); s.getConfig().Schedule.SendRequests || !strings.Contains(body, "Before your first send") {
		t.Error("sending was turned on before the first send was confirmed")
	}
	setOptions(s, func(c *config.Config) { c.Options.NoticesSeen = []string{sendGateID("default"), sendGateID("spouse")} })
	post(t, s, "/settings/automation", send)
	saved, err := config.Load(s.configPath)
	if err != nil || !saved.Schedule.SendRequests {
		t.Fatalf("the choice was not saved: %v", err)
	}
	post(t, s, "/settings/automation", url.Values{"action": {"interval"}, "interval_hours": {"12"}})
	if !s.getConfig().Schedule.SendRequests {
		t.Error("a form without the choice changed it")
	}
	send.Set("automation_task", "mailbox")
	post(t, s, "/settings/automation", send)
	if s.getConfig().Schedule.SendRequests {
		t.Error("back to mailbox only was not saved")
	}
}

func TestAutomationSaysAMailboxIsMissing(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	const want = "nothing to do until you connect your mailbox"
	if !strings.Contains(do(t, s, http.MethodGet, "/settings", false).Body.String(), want) {
		t.Error("no hint without a mailbox")
	}
	setOptions(s, func(c *config.Config) {
		c.Inbox = config.InboxConfig{Enabled: true, Email: "a@example.com", Server: "imap.example.com", Port: 993, Password: "x"}
	})
	if strings.Contains(do(t, s, http.MethodGet, "/settings", false).Body.String(), want) {
		t.Error("the hint stays with a mailbox")
	}
}
