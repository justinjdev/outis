// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/fsutil"
	"github.com/justinjdev/outis/internal/schedule"
)

// How another program on this computer, such as `outis mcp`, finds the web app
// that is running, or starts one of its own.
//
// A running web app writes its address to web.json. Anyone who can write there
// could name another program, and a file left by a crash may name whatever took
// the port since. So the reader puts a random secret in a new file only this
// user can read, and the web app must answer with an HMAC of its own address
// under that secret. Only a program that can read this data folder can do that,
// and because the address is part of it, nothing can pass the question on to
// the real Outis and use its answer.

const (
	addressFile = "web.json"
	checkPath   = "/web-check/"
	checkFile   = "web-check-" // and a random name
	checkTime   = time.Second  // the asker may hold a lock
)

var checkName = regexp.MustCompile(`^[A-Z2-7]{26}$`) // rand.Text

type webAddress struct {
	URL string `json:"url"`
}

func addressProof(secret []byte, address string) string {
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write([]byte("outis web " + address))
	return hex.EncodeToString(m.Sum(nil))
}

// loopbackURL is the address of a server listening at addr, or "" unless only
// this computer reaches it. One that listens on every address counts as not:
// another program can hold 127.0.0.1 on the same port and be reached instead.
func loopbackURL(addr net.Addr, https bool) string {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.IsLoopback() {
		return ""
	}
	scheme := "http://"
	if https {
		scheme = "https://"
	}
	return scheme + net.JoinHostPort(tcp.IP.String(), fmt.Sprint(tcp.Port))
}

// isLoopbackURL accepts only what loopbackURL writes.
func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	at, err := netip.ParseAddrPort(u.Host)
	return err == nil && at.Addr().IsLoopback() && at.Port() != 0 && raw == u.Scheme+"://"+at.String()
}

// publishAddress writes web.json until the returned func runs.
func (s *Server) publishAddress(address string) (remove func()) {
	if s.configPath == "" || address == "" { // no data folder of its own in tests
		return func() {}
	}
	removeOldChecks(s.dataDir)
	file := filepath.Join(s.dataDir, addressFile)
	data, err := json.Marshal(webAddress{address})
	if err == nil {
		err = fsutil.WriteFileAtomic(file, data, 0o600)
	}
	if err != nil {
		log.Printf("Warning: could not write %s: %v", addressFile, err)
		return func() {}
	}
	return func() {
		if readAddress(s.dataDir) == address { // another web app may have taken over
			_ = os.Remove(file)
		}
	}
}

// removeOldChecks takes away the files of programs that ended while asking.
func removeOldChecks(dir string) {
	files, _ := filepath.Glob(filepath.Join(dir, checkFile+"*"))
	for _, f := range files {
		if st, err := os.Lstat(f); err == nil && time.Since(st.ModTime()) > time.Minute {
			_ = os.Remove(f)
		}
	}
}

func readAddress(dir string) string {
	file := filepath.Join(dir, addressFile)
	if st, err := os.Lstat(file); err != nil || !st.Mode().IsRegular() || st.Size() > 1024 {
		return ""
	}
	data, err := os.ReadFile(file)
	var a webAddress
	if err != nil || json.Unmarshal(data, &a) != nil || !isLoopbackURL(a.URL) {
		return ""
	}
	return a.URL
}

// answerCheck proves that this server, at address, can read its data folder. It
// comes before the login and the passphrase, and gives away nothing: the name of
// the file to read is random and known only to who just wrote it.
func (s *Server) answerCheck(address string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, checkPath)
		if !ok || r.Method != http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		if address == "" || !s.hostAllowed(r.Host) || !checkName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		secret, err := os.ReadFile(filepath.Join(s.dataDir, checkFile+name))
		if err != nil || len(secret) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, addressProof(secret, address)) //nolint:gosec // hex, not markup
	})
}

// RunningAt is the address of the web app that runs on the data folder dir, or
// "" when none proves it does.
func RunningAt(dir string) string {
	address := readAddress(dir)
	if address == "" {
		return ""
	}
	removeOldChecks(dir)
	name, secret := rand.Text(), []byte(rand.Text())
	file := filepath.Join(dir, checkFile+name)
	if err := os.WriteFile(file, secret, 0o600); err != nil {
		return ""
	}
	defer func() { _ = os.Remove(file) }()

	client := &http.Client{
		Timeout:       checkTime,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // loopback only, and serve makes its own certificate
	}
	resp, err := client.Get(address + checkPath + name)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil || resp.StatusCode != http.StatusOK || !hmac.Equal(got, []byte(addressProof(secret, address))) {
		return ""
	}
	return address
}

// StartLocal serves this computer only, on a free port, until StopLocal, and
// returns the address. Unlike Start it opens no browser, prints nothing, runs no
// automatic cycles and does not write web.json, because it ends with the program
// that started it. A login password chosen for this data folder is asked for
// here too.
func (s *Server) StartLocal() (string, error) {
	pass, err := (&login{dir: s.dataDir}).password()
	if err != nil {
		return "", fmt.Errorf("outis cannot read its login file: %w", err)
	}
	if pass != nil {
		if _, err := s.enableLogin(); err != nil {
			return "", err
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.port, s.local = ln.Addr().(*net.TCPAddr).Port, true
	if s.login != nil { // the person may be logged in to an Outis of their own
		s.login.cookie = fmt.Sprintf("%s_%d", loginCookie, s.port)
	}
	srv := newHTTPServer(ln.Addr().String(), s.setupRouter())
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.shutDown {
		_ = ln.Close()
		return "", http.ErrServerClosed
	}
	s.httpServer = srv
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.Printf("The Outis page stopped: %v", err)
		}
	}()
	return loopbackURL(ln.Addr(), false), nil
}

// StopLocal ends what StartLocal started. A send job finishes the letter in
// hand first, if ctx allows; the rest is not sent.
func (s *Server) StopLocal(ctx context.Context) {
	sending := false
	if cfg := s.getConfig(); cfg != nil {
		for _, p := range cfg.GetProfiles() {
			if job := s.jobManager.GetActive(p.ID); job != nil {
				job.Cancel()
				sending = true
			}
		}
	}
	if s.Shutdown(ctx) != nil {
		s.lifeMu.Lock()
		_ = s.httpServer.Close()
		s.lifeMu.Unlock()
	}
	for sending && ctx.Err() == nil && s.cycleInProgress() { // a job holds the lock until its letter is done
		time.Sleep(50 * time.Millisecond)
	}
}

const (
	claudeCloses = "Claude started this page, and it closes with Claude."
	noOwnRuns    = claudeCloses + " It runs nothing by itself, so only your computer’s own scheduler can run Outis by itself from here."
	demoNoMail   = "This is the demo, with made-up people. It takes no mail account and sends nothing."
)

// refuseHere stops what an ordinary web app does but the one Claude started, or
// the demo, can't.
func (s *Server) refuseHere(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.local && !s.demo {
			next.ServeHTTP(w, r)
			return
		}
		limitFormBody(w, r)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		path := r.URL.Path
		switch {
		case s.local && path == "/settings/automation" && r.PostFormValue("action") == "enable":
			s.renderAutomationMessage(w, r, noOwnRuns, false)
		case s.demo && path == "/setup/test/send":
			writeFragment(w, http.StatusForbidden, `<div class="alert alert-error" translate="no" lang="en">`+demoNoMail+`</div>`)
		case s.demo && path == "/settings/inbox" && r.PostFormValue("disable") != "1":
			s.renderSettingsWithMessage(w, r, demoNoMail, false)
		case s.demo && r.PostFormValue("manual") != "1" && r.PostFormValue("mail_address")+r.PostFormValue("mail_username")+r.PostFormValue("mail_password") != "":
			http.Error(w, demoNoMail+" Go back to leave the account out.", http.StatusForbidden)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func hasMailAccount(cfg *config.Config) bool {
	if cfg.Email.Configured() || len(cfg.ConfiguredInboxes()) > 0 {
		return true
	}
	return slices.ContainsFunc(cfg.GetProfiles(), func(p config.NamedProfile) bool { return p.Mail != nil })
}

// StayDemo keeps a server on made-up data away from real mail servers, and from
// this computer's own scheduler, where the person's real schedule may be.
func (s *Server) StayDemo() {
	s.demo = true
	no := errors.New("the demo can't change this computer's schedule")
	s.osInstalled = func() bool { return false }
	s.installOS = func(schedule.Job) error { return no }
	s.removeOS = func() error { return no }
}

// ShowPage opens one of our own addresses in the default browser, and reports
// false where there is none to open.
func ShowPage(url string) bool {
	name, _ := browserCommand(runtime.GOOS, url)
	if name == "" {
		return false
	}
	if _, err := exec.LookPath(name); err != nil {
		return false
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false // a server: xdg-open would fail unseen
	}
	OpenBrowser(url)
	return true
}
