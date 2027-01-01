// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/smtptest"
)

// runServe starts s like `outis serve` and returns its data folder and address.
func runServe(t *testing.T, s *Server) (dir, address string) {
	t.Helper()
	stubOpenBrowser(t)
	s.port = freePort(t)
	done := make(chan error, 1)
	go func() { done <- s.Start() }()
	t.Cleanup(func() {
		_ = s.Shutdown(context.Background())
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for address == "" {
		if time.Now().After(deadline) {
			t.Fatal("no web app found")
		}
		time.Sleep(10 * time.Millisecond)
		address = RunningAt(s.dataDir)
	}
	return s.dataDir, address
}

func folderServer(t *testing.T) *Server {
	t.Helper()
	s := smokeServer(t)
	s.dataDir = filepath.Dir(s.configPath)
	return s
}

func writeAddress(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, addressFile), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestARunningWebAppIsFoundUntilItStops(t *testing.T) {
	s := folderServer(t)
	var file string
	t.Run("running", func(t *testing.T) {
		dir, address := runServe(t, s)
		file = filepath.Join(dir, addressFile)
		if !strings.HasPrefix(address, "http://127.0.0.1:") {
			t.Errorf("address = %q", address)
		}
		st, err := os.Stat(file)
		if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("%v, %v", st.Mode(), err)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, checkFile+"*")); len(left) != 0 {
			t.Errorf("left behind: %v", left)
		}
	})
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("still there after stopping: %v", err)
	}
}

// A web app that stops must not take away the address of one that started since.
func TestStoppingLeavesAnotherAddress(t *testing.T) {
	s := folderServer(t)
	remove := s.publishAddress("http://127.0.0.1:1")
	writeAddress(t, s.dataDir, `{"url":"http://127.0.0.1:2"}`)
	remove()
	if readAddress(s.dataDir) != "http://127.0.0.1:2" {
		t.Error("removed the other one's address")
	}
}

func TestOnlyLoopbackAddressesAreRead(t *testing.T) {
	dir := t.TempDir()
	for text, ok := range map[string]bool{
		`{"url":"http://127.0.0.1:8123"}`:   true,
		`{"url":"https://[::1]:8123"}`:      true,
		``:                                  false,
		`{`:                                 false,
		`{"url":""}`:                        false,
		`{"url":"http://localhost:8123"}`:   false, // whatever that name leads to
		`{"url":"http://192.168.1.5:8123"}`: false,
		`{"url":"http://example.com:8123"}`: false,
		`{"url":"http://127.0.0.1@example.com:8123"}`:    false,
		`{"url":"http://127.0.0.1:8123/automation?x=1"}`: false,
		`{"url":"http://u:p@127.0.0.1:8123"}`:            false,
		`{"url":"file:///etc/passwd"}`:                   false,
		`{"url":"javascript://127.0.0.1:8123"}`:          false,
		`{"url":"http://127.0.0.1"}`:                     false,
		`{"url":"http://127.0.0.1:8123 & calc"}`:         false,
		`{"url":"` + strings.Repeat(" ", 2000) + `x"}`:   false,
	} {
		writeAddress(t, dir, text)
		if got := readAddress(dir); (got != "") != ok {
			t.Errorf("%.60s: read %q", text, got)
		}
	}
}

func TestStaleAndForeignAddressesAreIgnored(t *testing.T) {
	dir := t.TempDir()
	if RunningAt(dir) != "" {
		t.Error("found one without a file")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + ln.Addr().String()
	_ = ln.Close()
	writeAddress(t, dir, `{"url":"`+closed+`"}`)
	if got := RunningAt(dir); got != "" {
		t.Errorf("nothing answers at %s", got)
	}

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") }))
	defer other.Close()
	writeAddress(t, dir, `{"url":"`+other.URL+`"}`)
	if got := RunningAt(dir); got != "" {
		t.Errorf("took another program for Outis at %s", got)
	}

	// the real Outis, but on another data folder
	_, address := runServe(t, folderServer(t))
	writeAddress(t, dir, `{"url":"`+address+`"}`)
	if got := RunningAt(dir); got != "" {
		t.Errorf("took another folder's Outis at %s", got)
	}
}

// A program that passes the question on to the real Outis gets an answer for
// the real address, which is worthless at its own.
func TestPassingTheCheckOnDoesNotWork(t *testing.T) {
	dir, address := runServe(t, folderServer(t))
	target, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	relay := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }})
	defer relay.Close()
	writeAddress(t, dir, `{"url":"`+relay.URL+`"}`)
	if got := RunningAt(dir); got != "" {
		t.Errorf("took the relay at %s", got)
	}
}

func TestCheckRevealsNothing(t *testing.T) {
	s := folderServer(t)
	const name = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if err := os.WriteFile(filepath.Join(s.dataDir, checkFile+name), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := s.answerCheck("http://127.0.0.1:1", http.NotFoundHandler())
	ask := func(host, path string) int {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		r.URL.Path = path
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("%s shows the file", path)
		}
		return rec.Code
	}
	if code := ask("127.0.0.1", checkPath+name); code != http.StatusOK {
		t.Errorf("the right question: %d", code)
	}
	for _, path := range []string{"../config.yaml", "x/../../config.yaml", strings.ToLower(name), "", strings.Repeat("A", 26)} {
		if code := ask("127.0.0.1", checkPath+path); code != http.StatusNotFound {
			t.Errorf("%q: %d", path, code)
		}
	}
	if code := ask("evil.example", checkPath+name); code != http.StatusNotFound {
		t.Errorf("another host name: %d", code)
	}
}

func startLocal(t *testing.T, s *Server) string {
	t.Helper()
	opened := stubOpenBrowser(t)
	address, err := s.StartLocal()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.StopLocal(ctx)
		if got := opened(); len(got) != 0 {
			t.Errorf("opened %v", got)
		}
	})
	return address
}

var noRedirects = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func TestStartLocalAnswersOnlyThisComputer(t *testing.T) {
	s := folderServer(t)
	address := startLocal(t, s)
	if !isLoopbackURL(address) {
		t.Fatalf("address = %q", address)
	}
	get := func(change func(*http.Request)) int {
		t.Helper()
		r, err := http.NewRequest(http.MethodGet, address+"/settings", nil)
		if err != nil {
			t.Fatal(err)
		}
		change(r)
		resp, err := noRedirects.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(func(*http.Request) {}); code != http.StatusOK {
		t.Errorf("GET /settings = %d", code)
	}
	if code := get(func(r *http.Request) { r.Host = "evil.example" }); code != http.StatusForbidden {
		t.Errorf("another host name = %d", code)
	}
	if code := get(func(r *http.Request) { r.Method = http.MethodPost; r.Header.Set("Sec-Fetch-Site", "cross-site") }); code != http.StatusForbidden {
		t.Errorf("a post from another site = %d", code)
	}
	for _, ip := range localIPs() {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strings.TrimPrefix(address, "http://127.0.0.1:")), time.Second); err == nil {
			_ = c.Close()
			t.Errorf("it answers at %s", ip)
		}
	}
	if s.stopScheduler != nil || readAddress(s.dataDir) != "" {
		t.Error("it runs cycles, or offers itself to others")
	}
}

func TestStartLocalKeepsTheLogin(t *testing.T) {
	s := folderServer(t)
	rounds := loginRounds
	loginRounds = 1
	t.Cleanup(func() { loginRounds = rounds })
	if err := (&login{dir: s.dataDir}).setPassword("long enough password"); err != nil {
		t.Fatal(err)
	}
	resp, err := noRedirects.Get(startLocal(t, s) + "/settings")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Header.Get("Location") != "/login" {
		t.Errorf("%d to %q, want the login", resp.StatusCode, resp.Header.Get("Location"))
	}

	broken := folderServer(t)
	if err := os.WriteFile(filepath.Join(broken.dataDir, loginFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := broken.StartLocal(); err == nil {
		t.Error("a login that can't be read was skipped")
	}
}

func TestStopLocalFinishesTheLetterInHand(t *testing.T) {
	relay := smtptest.Start(t)
	s := lettersServer(t, relay)
	setOptions(s, func(c *config.Config) { c.Options.RateLimitMs = 200 })
	if _, err := s.StartLocal(); err != nil {
		t.Fatal(err)
	}
	job := sentJob(t, s, approve(t, s, getLetters(t, s), "infopay", "whitepages", "beenverified"))
	for len(relay.Recipients()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.StopLocal(ctx)
	if s.cycleInProgress() || job.GetStatus() != JobStatusCancelled {
		t.Error("still sending")
	}
	sent, err := s.historyStore.GetAllRequests("default")
	if err != nil || len(sent) != len(relay.Recipients()) || len(sent) == 3 {
		t.Errorf("%d in the history, %d sent, %v", len(sent), len(relay.Recipients()), err)
	}
}

func TestLeaveOSAlone(t *testing.T) {
	s := smokeServer(t)
	s.osInstalled = func() bool { return true }
	s.LeaveOSAlone()
	if s.osInstalled() || s.installOS(schedule.Job{}) == nil || s.removeOS() == nil {
		t.Error("the demo reaches the computer's scheduler")
	}
}

func TestShowPageRespectsNoBrowser(t *testing.T) {
	opened := stubOpenBrowser(t)
	t.Setenv("OUTIS_"+noBrowserEnv, "1")
	if ShowPage("http://127.0.0.1:1/") || len(opened()) != 0 {
		t.Error("said it opened a browser")
	}
}
