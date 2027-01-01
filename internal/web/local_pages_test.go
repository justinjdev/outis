// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

func fetch(t *testing.T, c *http.Client, method, address string, form url.Values) (code int, body string) {
	t.Helper()
	req, err := http.NewRequest(method, address, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

const (
	closesText = "Claude started this page, and it closes with Claude."
	onlyOSText = "so only your computer’s own scheduler can run Outis by itself from here"
)

// The page Claude started runs no cycles, so it neither offers nor promises
// them; the computer's own scheduler works as on any other page.
func TestStartedAppPromisesNoCyclesOfItsOwn(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	setOptions(s, func(c *config.Config) {
		c.Schedule.Enabled, c.Schedule.SendRequests = true, true
		c.Options.NoticesSeen = []string{"first-send-default"}
	})
	if err := config.Save(s.configPath, s.getConfig()); err != nil {
		t.Fatal(err)
	}
	if err := schedule.SaveState(s.dataDir, schedule.State{LastRun: time.Now(), Mode: "serve"}); err != nil {
		t.Fatal(err)
	}
	installed := false
	s.osInstalled = func() bool { return installed }
	address := startLocal(t, s)
	promises := []string{"while this web app is running", "while this web app is open", "Run while this app is open", "only runs while it's open", "only runs while it&#39;s open", "while it is running", "The next letters go out", "Next run"}

	for _, page := range []string{"/settings", "/letters"} {
		_, body := fetch(t, http.DefaultClient, http.MethodGet, address+page, nil)
		for _, p := range promises {
			if strings.Contains(body, p) {
				t.Errorf("%s says %q", page, p)
			}
		}
		for _, want := range []string{closesText, onlyOSText} {
			if !strings.Contains(body, want) {
				t.Errorf("%s does not say %q", page, want)
			}
		}
	}
	if _, body := fetch(t, http.DefaultClient, http.MethodGet, address+"/settings", nil); schedule.Supported() && !strings.Contains(body, "Schedule with my OS") {
		t.Error("the computer's scheduler is not offered")
	}

	setOptions(s, func(c *config.Config) { c.Schedule.Enabled = false })
	if err := config.Save(s.configPath, s.getConfig()); err != nil {
		t.Fatal(err)
	}
	if _, body := fetch(t, http.DefaultClient, http.MethodPost, address+"/settings/automation", url.Values{"action": {"enable"}}); s.getConfig().Schedule.Enabled || strings.Contains(body, "Automation is on") || strings.Count(body, onlyOSText) < 2 {
		t.Error("turned on cycles that will not run, or did not say why")
	}

	installed = true
	_, body := fetch(t, http.DefaultClient, http.MethodGet, address+"/settings", nil)
	if !strings.Contains(body, "Next run") || !strings.Contains(body, "Scheduled by your OS") {
		t.Error("the computer's schedule is not shown")
	}
	if _, body = fetch(t, http.DefaultClient, http.MethodGet, address+"/letters", nil); !strings.Contains(body, "The next letters go out") || strings.Contains(body, onlyOSText) {
		t.Error("the Letters page does not count on the computer's schedule")
	}
}

func TestOrdinaryPagesSayNothingOfClaude(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for _, page := range []string{"/settings", "/letters", "/brokers"} {
		if body := do(t, s, http.MethodGet, page, false).Body.String(); strings.Contains(body, "closes with Claude") {
			t.Errorf("%s does", page)
		}
	}
}

// Nothing typed into the demo's page may reach a real mail server or be kept.
func TestDemoTakesNoMailAccount(t *testing.T) {
	relay := smtptest.Start(t)
	s := folderServer(t)
	s.StayDemo()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Timeout: 10 * time.Second, Jar: jar}
	address := startLocal(t, s)
	before, err := os.ReadFile(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	account := url.Values{
		"mail_provider": {"custom"}, "mail_address": {"jane@example.org"}, "mail_username": {"jane"}, "mail_password": {"made-up"},
		"smtp_host": {relay.Host}, "smtp_port": {"587"}, "imap_host": {relay.Host}, "imap_port": {"993"},
		"profile_id": {"second"}, "first_name": {"Jane"}, "last_name": {"Doe"}, "email": {"jane@example.org"}, "country": {"NO"},
	}
	fetch(t, c, http.MethodPost, address+"/setup/profile", url.Values{"first_name": {"Jane"}, "last_name": {"Doe"}, "email": {"jane@example.org"}, "country": {"NO"}})
	for _, path := range []string{"/setup/email", "/setup/test/send", "/settings/inbox", "/settings/profiles/new", "/settings/profiles/default/edit"} {
		if code, body := fetch(t, c, http.MethodPost, address+path, account); !strings.Contains(body, "This is the demo") {
			t.Errorf("%s: %d without the reason", path, code)
		}
	}
	fetch(t, c, http.MethodGet, address+"/setup/complete", nil)
	after, err := os.ReadFile(s.configPath)
	if err != nil || string(after) != string(before) {
		t.Errorf("saved: %v\n%s", err, after)
	}
	err = s.act().Update(func(c *config.Config) error { c.Email = relay.Email("jane@example.org"); return nil })
	if err == nil || !strings.Contains(err.Error(), "This is the demo") {
		t.Errorf("another way in: %v", err)
	}
	if err := s.act().Update(func(c *config.Config) error { c.Options.MinimalDetails = true; return nil }); err != nil {
		t.Errorf("another setting: %v", err)
	}
	if len(relay.Recipients()) != 0 {
		t.Error("the demo sent mail")
	}
}

// Browsers keep one cookie jar for every port of this computer.
func TestTwoLoginsOnOneComputer(t *testing.T) {
	rounds := loginRounds
	loginRounds = 1
	t.Cleanup(func() { loginRounds = rounds })
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Timeout: 5 * time.Second, Jar: jar, CheckRedirect: noRedirects.CheckRedirect}
	var addresses []string
	for range 2 {
		s := folderServer(t)
		if err := (&login{dir: s.dataDir}).setPassword("long enough password"); err != nil {
			t.Fatal(err)
		}
		address := startLocal(t, s)
		addresses = append(addresses, address)
		fetch(t, c, http.MethodPost, address+"/login", url.Values{"password": {"long enough password"}})
	}
	for _, address := range addresses {
		if code, _ := fetch(t, c, http.MethodGet, address+"/settings", nil); code != http.StatusOK {
			t.Errorf("logged out: %d", code)
		}
	}
	fetch(t, c, http.MethodPost, addresses[0]+"/logout", nil)
	if code, _ := fetch(t, c, http.MethodGet, addresses[0]+"/settings", nil); code == http.StatusOK {
		t.Error("still logged in after logging out")
	}
	if code, _ := fetch(t, c, http.MethodGet, addresses[1]+"/settings", nil); code != http.StatusOK {
		t.Errorf("logging out of one ended the other: %d", code)
	}
}

// Another program can hold 127.0.0.1 on a port this server has on every
// address, so only a server on loopback alone offers itself.
func TestOnlyALoopbackServerIsOffered(t *testing.T) {
	for ip, ok := range map[string]bool{"127.0.0.1": true, "::1": true, "0.0.0.0": false, "::": false, "192.168.1.5": false} {
		if got := loopbackURL(&net.TCPAddr{IP: net.ParseIP(ip), Port: 8123}, false); (got != "") != ok {
			t.Errorf("%s: %q", ip, got)
		}
	}
}

func TestLeftoverCheckFilesGo(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, checkFile+"OLD"), filepath.Join(dir, checkFile+"FRESH")
	for _, f := range []string{old, fresh} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	writeAddress(t, dir, `{"url":"http://127.0.0.1:1"}`)
	RunningAt(dir)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old one: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil { // another program may be asking right now
		t.Errorf("the fresh one: %v", err)
	}
}
