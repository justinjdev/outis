// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestPageURLNamesOnlyListedPages(t *testing.T) {
	s := smokeServer(t)
	s.port = 8123
	for _, page := range []string{"", "Mail", "/settings", "../letters", "https://other.example", "reset", "settings?x=1"} {
		if url, here := s.PageURL(page); url != "" || here {
			t.Errorf("%q leads to %q", page, url)
		}
	}
	for page, path := range pagePaths {
		url, here := s.PageURL(page)
		if url != "http://localhost:8123"+path || !here {
			t.Errorf("%s: %q, %v", page, url, here)
		}
		if code := do(t, s, http.MethodGet, path, false).Code; code >= 400 { // some lead on to another page first
			t.Errorf("%s answers %d", path, code)
		}
	}
	s.HTTPS = true
	if url, _ := s.PageURL("unlock"); url != "https://localhost:8123/unlock" {
		t.Errorf("with HTTPS: %q", url)
	}
	s.ListenHost = "0.0.0.0"
	if url, here := s.PageURL("unlock"); here || !strings.HasSuffix(url, ":8123/unlock") {
		t.Errorf("on a network: %q, opened here: %v", url, here)
	}
}

func TestShowPageRespectsNoBrowser(t *testing.T) {
	opened := stubOpenBrowser(t)
	t.Setenv("OUTIS_"+noBrowserEnv, "1")
	if ShowPage("http://127.0.0.1:1/") || len(opened()) != 0 {
		t.Error("said it opened a browser")
	}
}
