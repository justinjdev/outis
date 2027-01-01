// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testPassword = "correct horse battery"

// networkServer answers beyond this computer, so it has a login. code is the
// one-time code that starts it.
func networkServer(t *testing.T) (s *Server, code string) {
	t.Helper()
	old := loginRounds
	loginRounds = 10
	t.Cleanup(func() { loginRounds = old })
	s = smokeServer(t)
	s.dataDir = t.TempDir()
	s.ListenHost = "0.0.0.0"
	code, err := s.enableLogin()
	if err != nil || code == "" {
		t.Fatalf("enableLogin = %q, %v", code, err)
	}
	return s, code
}

// visit sends a request the way a browser on another device would.
func visit(s *Server, method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.setupRouter().ServeHTTP(rec, req)
	return rec
}

func loginCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == loginCookie && c.Value != "" {
			return c
		}
	}
	t.Fatalf("no login cookie: %d %s", rec.Code, rec.Body.String())
	return nil
}

func choosePassword(t *testing.T, s *Server, code string) *http.Cookie {
	t.Helper()
	return loginCookieOf(t, visit(s, http.MethodPost, "/login", url.Values{"code": {code}, "new": {testPassword}, "confirm": {testPassword}}))
}

func TestLoginGuardsEveryPage(t *testing.T) {
	s, code := networkServer(t)
	for _, step := range []string{"before a password is chosen", "after"} {
		for path, want := range map[string]int{"/": 303, "/letters": 303, "/settings": 303, "/export": 303, "/setup/": 303, "/unlock": 303, "/healthz": 200, "/static/css/app.css": 200, "/login": 200} {
			if rec := visit(s, http.MethodGet, path, nil); rec.Code != want {
				t.Errorf("%s: GET %s = %d, want %d", step, path, rec.Code, want)
			}
		}
		for _, path := range []string{"/letters", "/api/history/clear", "/settings/login", "/logout", "/healthz"} {
			if rec := visit(s, http.MethodPost, path, nil); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s: POST %s = %d", step, path, rec.Code)
			}
		}
		if step == "after" {
			break
		}
		choosePassword(t, s, code)
	}
}

// The login page is the one page a stranger on the network can see.
func TestLoginPageGivesNothingAway(t *testing.T) {
	s, _ := networkServer(t)
	page := visit(s, http.MethodGet, "/login", nil).Body.String()
	for _, p := range s.getConfig().GetProfiles() {
		for _, secret := range []string{p.FirstName + " " + p.LastName, p.Email, `value="` + p.ID + `"`} {
			if strings.Contains(page, secret) {
				t.Errorf("the page shows %q", secret)
			}
		}
	}
	if strings.Contains(page, `class="nav-link`) || strings.Contains(page, `action="/api/`) {
		t.Error("the page has the menu or forms that need a login")
	}
}

func TestChoosingThePassword(t *testing.T) {
	s, code := networkServer(t)
	for name, form := range map[string]url.Values{
		"wrong code":  {"code": {"AAAA-AAAA-AAAA"}, "new": {testPassword}, "confirm": {testPassword}},
		"no code":     {"new": {testPassword}, "confirm": {testPassword}},
		"short":       {"code": {code}, "new": {"short"}, "confirm": {"short"}},
		"not equal":   {"code": {code}, "new": {testPassword}, "confirm": {testPassword + "x"}},
		"login first": {"password": {testPassword}},
	} {
		if rec := visit(s, http.MethodPost, "/login", form); len(rec.Result().Cookies()) != 0 || rec.Code < 400 {
			t.Errorf("%s: %d, cookies %v", name, rec.Code, rec.Result().Cookies())
		}
	}
	c := loginCookieOf(t, visit(s, http.MethodPost, "/login", url.Values{"code": {" " + strings.ToLower(strings.ReplaceAll(code, "-", " "))}, "new": {testPassword}, "confirm": {testPassword}}))
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge <= 0 {
		t.Errorf("cookie = %+v", c)
	}
	if rec := visit(s, http.MethodGet, "/settings", nil, c); rec.Code != http.StatusOK {
		t.Errorf("logged in: %d", rec.Code)
	}
	if rec := visit(s, http.MethodPost, "/login", url.Values{"code": {code}, "new": {"another password"}, "confirm": {"another password"}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("the code worked twice: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(s.dataDir, setupCodeFile)); !os.IsNotExist(err) {
		t.Errorf("the code file is still there: %v", err)
	}
	stored, err := os.ReadFile(filepath.Join(s.dataDir, loginFile))
	if err != nil || strings.Contains(string(stored), testPassword) {
		t.Errorf("stored login: %v", err)
	}
	if fi, _ := os.Stat(filepath.Join(s.dataDir, loginFile)); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestLoginAndLogOut(t *testing.T) {
	s, code := networkServer(t)
	first := choosePassword(t, s, code)
	if rec := visit(s, http.MethodPost, "/login", url.Values{"password": {"wrong"}}); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Errorf("wrong password: %d", rec.Code)
	}
	second := loginCookieOf(t, visit(s, http.MethodPost, "/login", url.Values{"password": {testPassword}}))
	if first.Value == second.Value {
		t.Error("two logins share a session")
	}
	if rec := visit(s, http.MethodPost, "/logout", nil, first); rec.Code != http.StatusSeeOther {
		t.Errorf("log out = %d", rec.Code)
	}
	if rec := visit(s, http.MethodGet, "/", nil, first); rec.Code != http.StatusSeeOther {
		t.Error("the session outlived its log out")
	}
	if rec := visit(s, http.MethodGet, "/", nil, second); rec.Code != http.StatusOK {
		t.Error("logging out on one device logged out the other")
	}
}

func TestLoginSlowsGuessing(t *testing.T) {
	s, code := networkServer(t)
	in := choosePassword(t, s, code)
	last := 0
	for range 25 {
		last = visit(s, http.MethodPost, "/login", url.Values{"password": {"guess"}}).Code
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("guess 25 = %d", last)
	}
	if rec := visit(s, http.MethodGet, "/", nil, in); rec.Code != http.StatusOK {
		t.Error("guessing locked out someone who is logged in")
	}
}

func TestChangingThePasswordEndsOtherSessions(t *testing.T) {
	s, code := networkServer(t)
	other := choosePassword(t, s, code)
	mine := loginCookieOf(t, visit(s, http.MethodPost, "/login", url.Values{"password": {testPassword}}))
	next := "an even better password"
	if rec := visit(s, http.MethodPost, "/settings/login", url.Values{"current": {"wrong"}, "new": {next}, "confirm": {next}}, mine); !strings.Contains(rec.Body.String(), "current password is wrong") {
		t.Errorf("wrong current password: %d", rec.Code)
	}
	mine = loginCookieOf(t, visit(s, http.MethodPost, "/settings/login", url.Values{"current": {testPassword}, "new": {next}, "confirm": {next}}, mine))
	if rec := visit(s, http.MethodGet, "/", nil, other); rec.Code != http.StatusSeeOther {
		t.Error("the other session still works")
	}
	if rec := visit(s, http.MethodGet, "/", nil, mine); rec.Code != http.StatusOK {
		t.Error("changing the password logged me out")
	}
	if rec := visit(s, http.MethodPost, "/login", url.Values{"password": {testPassword}}); rec.Code != http.StatusUnauthorized {
		t.Error("the old password still works")
	}
}

func TestResetLoginStartsOver(t *testing.T) {
	s, code := networkServer(t)
	in := choosePassword(t, s, code)
	fresh, err := ResetLogin(s.dataDir)
	if err != nil || fresh == code {
		t.Fatalf("ResetLogin = %q, %v", fresh, err)
	}
	if rec := visit(s, http.MethodGet, "/", nil, in); rec.Code != http.StatusSeeOther {
		t.Error("the old session survived")
	}
	choosePassword(t, s, fresh)
}

func TestExpiredSession(t *testing.T) {
	s, code := networkServer(t)
	in := choosePassword(t, s, code)
	s.login.now = func() time.Time { return time.Now().Add(loginTTL + time.Minute) }
	if rec := visit(s, http.MethodGet, "/", nil, in); rec.Code != http.StatusSeeOther {
		t.Error("the session never ends")
	}
}

// A damaged file must not reopen the first-visit form or let anyone in.
func TestBrokenLoginFileLocksEverything(t *testing.T) {
	s, code := networkServer(t)
	in := choosePassword(t, s, code)
	if err := os.WriteFile(filepath.Join(s.dataDir, loginFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := visit(s, http.MethodGet, "/", nil, in); rec.Code == http.StatusOK {
		t.Error("still in")
	}
	if rec := visit(s, http.MethodGet, "/login", nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("login page = %d", rec.Code)
	}
	if rec := visit(s, http.MethodPost, "/login", url.Values{"code": {code}, "new": {testPassword}, "confirm": {testPassword}, "password": {""}}); len(rec.Result().Cookies()) != 0 {
		t.Error("let in")
	}
}

func TestNoLoginOnThisComputer(t *testing.T) {
	s := smokeServer(t)
	if page := visit(s, http.MethodGet, "/settings", nil); page.Code != http.StatusOK || strings.Contains(page.Body.String(), "/logout") {
		t.Errorf("GET /settings = %d", page.Code)
	}
	if rec := visit(s, http.MethodGet, "/login", nil); rec.Code != http.StatusSeeOther {
		t.Errorf("GET /login = %d", rec.Code)
	}
}
