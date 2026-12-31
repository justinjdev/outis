// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Choices made while the app was called Delistd still count, until a new one is made.
func TestOldCookieNamesAreStillRead(t *testing.T) {
	s := newTestServer(t, testConfig("default", "spouse"))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "delistd_lang", Value: "de"})        //nolint:gosec // test client cookie
	r.AddCookie(&http.Cookie{Name: "delistd_profile", Value: "spouse"}) //nolint:gosec // test client cookie
	if l, p := requestLang(r), s.activeProfile(r).ID; l != "de" || p != "spouse" {
		t.Errorf("old cookies: language %q, profile %q", l, p)
	}
	r.AddCookie(&http.Cookie{Name: langCookie, Value: "fr"})               //nolint:gosec // test client cookie
	r.AddCookie(&http.Cookie{Name: activeProfileCookie, Value: "default"}) //nolint:gosec // test client cookie
	if l, p := requestLang(r), s.activeProfile(r).ID; l != "fr" || p != "default" {
		t.Errorf("new cookies must win: language %q, profile %q", l, p)
	}
}
