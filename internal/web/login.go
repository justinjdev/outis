// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/justinjdev/outis/internal/fsutil"
)

// The login exists only when the web UI answers beyond this computer. One
// password, chosen on the first visit with a one-time code that proves the
// visitor can read the server's output or data folder.

const (
	loginFile      = "web-login.json"
	setupCodeFile  = "setup-code"
	loginCookie    = "outis_login" // browsers share it between all ports of one host
	loginTTL       = 30 * 24 * time.Hour
	minPasswordLen = 10
	maxLogins      = 200
)

// loginRounds is a var so tests need not wait; the file keeps the count used.
var loginRounds = 600_000

type passwordHash struct {
	Salt   []byte `json:"salt"`
	Hash   []byte `json:"hash"`
	Rounds int    `json:"rounds"`
}

func hashPassword(pass string) (*passwordHash, error) {
	h := &passwordHash{Salt: make([]byte, 16), Rounds: loginRounds}
	if _, err := rand.Read(h.Salt); err != nil {
		return nil, err
	}
	var err error
	h.Hash, err = pbkdf2.Key(sha256.New, pass, h.Salt, h.Rounds, 32)
	return h, err
}

func (h *passwordHash) matches(pass string) bool {
	got, err := pbkdf2.Key(sha256.New, pass, h.Salt, h.Rounds, 32)
	return err == nil && subtle.ConstantTimeCompare(got, h.Hash) == 1
}

type loginSession struct {
	salt    string // of the password it was opened with: a new password ends it
	expires time.Time
}

// login reads its files on every use, so a reset from the command line counts
// at once. Sessions live in memory: a restart asks everyone to log in again.
type login struct {
	dir    string
	now    func() time.Time
	cookie string // its name: loginCookie, or one of its own beside another Outis

	mu       sync.Mutex // also keeps password checks to one at a time
	sessions map[[32]byte]loginSession
}

// password is the stored one, nil when none was chosen yet. A file that cannot
// be read is an error, never a missing password.
func (l *login) password() (*passwordHash, error) {
	data, err := os.ReadFile(filepath.Join(l.dir, loginFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h passwordHash
	if err := json.Unmarshal(data, &h); err != nil {
		return nil, fmt.Errorf("%s: %w", loginFile, err)
	}
	if len(h.Salt) < 16 || len(h.Hash) != 32 || h.Rounds < 1 {
		return nil, fmt.Errorf("%s is damaged", loginFile)
	}
	return &h, nil
}

func (l *login) setPassword(pass string) error {
	h, err := hashPassword(pass)
	if err != nil {
		return err
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(l.dir, loginFile), data, 0o600); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(l.dir, setupCodeFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func plainCode(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(s)))
}

func (l *login) codeMatches(typed string) bool {
	data, err := os.ReadFile(filepath.Join(l.dir, setupCodeFile))
	want := plainCode(string(data))
	return err == nil && want != "" && subtle.ConstantTimeCompare([]byte(plainCode(typed)), []byte(want)) == 1
}

// newSetupCode writes a fresh one-time code: 60 random bits in base32.
func newSetupCode(dir string) (string, error) {
	r := rand.Text()
	code := r[:4] + "-" + r[4:8] + "-" + r[8:12]
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return code, fsutil.WriteFileAtomic(filepath.Join(dir, setupCodeFile), []byte(code+"\n"), 0o600)
}

// ResetLogin forgets the password of the web UI whose data is in dir and
// returns the one-time code for choosing a new one.
func ResetLogin(dir string) (string, error) {
	code, err := newSetupCode(dir)
	if err != nil {
		return "", err
	}
	if err := os.Remove(filepath.Join(dir, loginFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return code, nil
}

// enableLogin puts the login in front of every page. code is the one-time code
// when no password was chosen yet.
func (s *Server) enableLogin() (code string, err error) {
	l := &login{dir: s.dataDir, now: time.Now, cookie: loginCookie, sessions: map[[32]byte]loginSession{}}
	pass, err := l.password()
	if err != nil {
		return "", err
	}
	if pass == nil {
		data, err := os.ReadFile(filepath.Join(l.dir, setupCodeFile))
		switch {
		case err == nil && plainCode(string(data)) != "":
			code = strings.TrimSpace(string(data))
		case err == nil || errors.Is(err, fs.ErrNotExist):
			if code, err = newSetupCode(l.dir); err != nil {
				return "", err
			}
		default:
			return "", err
		}
	}
	s.login = l
	return code, nil
}

// open starts a session under the current password and returns its cookie.
func (l *login) open(r *http.Request, pass *passwordHash) *http.Cookie {
	token := rand.Text() + rand.Text()
	now := l.now()
	maps.DeleteFunc(l.sessions, func(_ [32]byte, s loginSession) bool { return now.After(s.expires) })
	if len(l.sessions) >= maxLogins {
		var oldest [32]byte
		first := true
		for k, v := range l.sessions {
			if first || v.expires.Before(l.sessions[oldest].expires) {
				oldest, first = k, false
			}
		}
		delete(l.sessions, oldest)
	}
	l.sessions[sha256.Sum256([]byte(token))] = loginSession{salt: string(pass.Salt), expires: now.Add(loginTTL)}
	return &http.Cookie{Name: l.cookie, Value: token, Path: "/", HttpOnly: true, Secure: secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: int(loginTTL / time.Second)} //nolint:gosec // Secure is set whenever the page is served over HTTPS
}

func (l *login) tokenKey(r *http.Request) (key [32]byte, ok bool) {
	c, err := r.Cookie(l.cookie)
	if err != nil || c.Value == "" {
		return key, false
	}
	return sha256.Sum256([]byte(c.Value)), true
}

func (l *login) loggedIn(r *http.Request) bool {
	key, ok := l.tokenKey(r)
	if !ok {
		return false
	}
	pass, err := l.password()
	if err != nil || pass == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	sess, ok := l.sessions[key]
	return ok && sess.salt == string(pass.Salt) && !l.now().After(sess.expires)
}

// requireLogin lets nobody past the login page without a session. Only the
// page itself, its assets and the health check are open.
func (s *Server) requireLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case s.login == nil, path == "/login", path == "/healthz", strings.HasPrefix(path, "/static/"), s.login.loggedIn(r):
			next.ServeHTTP(w, r)
		case r.Header.Get("HX-Request") != "":
			w.Header().Set("HX-Redirect", "/login")
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == http.MethodGet && !strings.HasPrefix(path, "/api/"):
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		default:
			http.Error(w, "Log in first", http.StatusUnauthorized)
		}
	})
}

// renderLogin shows the first-visit form or the password field. It passes no
// profile or settings to the layout: strangers on the network can open it.
func (s *Server) renderLogin(w http.ResponseWriter, r *http.Request, status int, first bool, msg string) {
	if status != http.StatusOK {
		htmlStatus(w, status)
	}
	writeHTML(w, s.templates["login.html"], "layout", map[string]any{
		"Title": "Log in", "Bare": true, "First": first, "Error": msg, "MinLength": minPasswordLen, "Lang": requestLang(r),
	})
}

func checkNewPassword(r *http.Request) string {
	next := r.PostFormValue("new")
	if utf8.RuneCountInString(next) < minPasswordLen {
		return fmt.Sprintf("Use at least %d characters.", minPasswordLen)
	}
	if next != r.PostFormValue("confirm") {
		return "The two passwords are not the same."
	}
	return ""
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.login == nil || s.login.loggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	l := s.login
	pass, err := l.password()
	if err != nil {
		http.Error(w, "Outis cannot read its login file, so nobody can log in: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodGet {
		s.renderLogin(w, r, http.StatusOK, pass == nil, "")
		return
	}
	limitFormBody(w, r)
	if !s.rateLimiter.Allow(rateKey(r, "login")) || s.unlockLimit.Full("login") {
		s.renderLogin(w, r, http.StatusTooManyRequests, pass == nil, "Too many tries. Wait a minute first.")
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if pass, err = l.password(); err != nil { // someone else may have just chosen it
		http.Error(w, "Outis cannot read its login file.", http.StatusInternalServerError)
		return
	}
	if pass != nil {
		if !pass.matches(r.PostFormValue("password")) {
			s.unlockLimit.Allow("login")
			s.renderLogin(w, r, http.StatusUnauthorized, false, "That password is not right.")
			return
		}
	} else {
		if !l.codeMatches(r.PostFormValue("code")) {
			s.unlockLimit.Allow("login")
			s.renderLogin(w, r, http.StatusUnauthorized, true, "That code is not right.")
			return
		}
		if msg := checkNewPassword(r); msg != "" {
			s.renderLogin(w, r, http.StatusBadRequest, true, msg)
			return
		}
		if err := l.setPassword(r.PostFormValue("new")); err != nil {
			http.Error(w, "Could not save the password: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if pass, err = l.password(); err != nil || pass == nil {
			http.Error(w, "Could not read the password back.", http.StatusInternalServerError)
			return
		}
	}
	http.SetCookie(w, l.open(r, pass))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.login == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if key, ok := s.login.tokenKey(r); ok {
		s.login.mu.Lock()
		delete(s.login.sessions, key)
		s.login.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: s.login.cookie, Path: "/", HttpOnly: true, Secure: secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: -1}) //nolint:gosec // Secure is set whenever the page is served over HTTPS
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// handleSettingsLogin changes the password. Every other session ends.
func (s *Server) handleSettingsLogin(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	say := func(msg string, ok bool) {
		s.renderSettings(w, r, map[string]any{"LoginMessage": msg, "LoginSuccess": ok})
	}
	if s.login == nil {
		http.Error(w, "There is no login on this computer.", http.StatusBadRequest)
		return
	}
	if !s.rateLimiter.Allow(rateKey(r, "login")) || s.unlockLimit.Full("login") {
		htmlStatus(w, http.StatusTooManyRequests)
		say("Too many tries. Wait a minute first.", false)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	l := s.login
	l.mu.Lock()
	defer l.mu.Unlock()
	pass, err := l.password()
	if err != nil || pass == nil || !pass.matches(r.PostFormValue("current")) {
		s.unlockLimit.Allow("login")
		say("The current password is wrong.", false)
		return
	}
	if msg := checkNewPassword(r); msg != "" {
		say(msg, false)
		return
	}
	if err := l.setPassword(r.PostFormValue("new")); err != nil {
		say("Could not save the password: "+err.Error(), false)
		return
	}
	if pass, err = l.password(); err != nil || pass == nil {
		say("Could not read the password back.", false)
		return
	}
	http.SetCookie(w, l.open(r, pass))
	say("Password changed. Every other device has to log in again.", true)
}
