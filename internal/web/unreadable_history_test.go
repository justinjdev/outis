// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// closedHistory gives s a history that can no longer be read.
func closedHistory(t *testing.T, s *Server) {
	t.Helper()
	store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	s.historyStore = store
}

// Without the history every company looks unwritten, so sending would write to
// all of them again. Both servers have nothing left to confirm.
func TestNothingIsSentWhileTheHistoryCantBeRead(t *testing.T) {
	relay := smtptest.Start(t)
	s := sendServer(t, relay)
	closedHistory(t, s)
	for _, path := range []string{"/api/send/spokeo", "/api/send-all", "/api/send-preview"} {
		rec := post(t, s, path, nil)
		if rec.Code < 400 || !strings.Contains(rec.Body.String(), "read its history") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// the person sends these, and would write twice
	if rec := get(t, s, "/export/drafts.zip"); rec.Code < 400 || !strings.Contains(rec.Body.String(), "read its history") {
		t.Errorf("drafts: %d", rec.Code)
	}

	s = lettersServer(t, relay)
	page := getLetters(t, s)
	closedHistory(t, s)
	rec := approve(t, s, page, "spokeo")
	if rec.Code < 400 || !strings.Contains(rec.Body.String(), "read its history") {
		t.Errorf("letters: %d", rec.Code)
	}

	if got := relay.Recipients(); len(got) != 0 {
		t.Errorf("wrote to %v", got)
	}
}
