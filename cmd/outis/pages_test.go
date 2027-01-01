// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/mcpserver"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/justinjdev/outis/internal/web"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testPages are pages that open no browser, and what they would have shown.
func testPages(t *testing.T, e *cliEnv) (*pages, *[]string) {
	t.Helper()
	t.Setenv("OUTIS_NO_BROWSER", "1")
	p := newPages(e.cfgPath, e.brokersPath, false)
	var shown []string
	p.show = func(url string) bool { shown = append(shown, url); return true }
	t.Cleanup(p.close)
	return p, &shown
}

// serveOn runs the web app on e's data folder like `outis serve`, on a free port.
func serveOn(t *testing.T, e *cliEnv) (address string) {
	t.Helper()
	t.Setenv("OUTIS_NO_BROWSER", "1")
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	env, err := actions.Load(e.cfgPath, e.brokersPath, store, "web")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	s, err := web.NewServer(port, env.Cfg, e.cfgPath, env.Brokers, store, env.Engine)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Start() }()
	t.Cleanup(func() {
		_ = s.Shutdown(context.Background())
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = store.Close()
	})
	for deadline := time.Now().Add(10 * time.Second); address == ""; address = web.RunningAt(filepath.Dir(e.cfgPath)) {
		if time.Now().After(deadline) {
			t.Fatal("the web app did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return address
}

func answers(address string) bool {
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(address, "http://"), time.Second)
	if err == nil {
		_ = conn.Close()
	}
	return err == nil
}

func TestOnlyListedPagesOpen(t *testing.T) {
	p, shown := testPages(t, newCLIEnv(t, manualConfig))
	for _, page := range []string{"", "Mail", "/settings", "../letters", "https://other.example", "reset", "settings?x=1"} {
		if url, opened, err := p.open(page); err == nil || url != "" || opened {
			t.Errorf("%q opened %q", page, url)
		}
	}
	if len(*shown) != 0 || p.server != nil {
		t.Errorf("shown %v, started %v", *shown, p.server != nil)
	}
	for page, path := range pagePaths {
		got, opened, err := p.open(page)
		if err != nil || !opened || got != p.address+path {
			t.Errorf("%s: %q, %v, %v", page, got, opened, err)
			continue
		}
		resp, err := http.Get(got) //nolint:gosec // the server this test started
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s answers %d", path, resp.StatusCode)
		}
	}
}

func TestPagesUseTheWebAppThatRuns(t *testing.T) {
	e := newCLIEnv(t, manualConfig)
	address := serveOn(t, e)
	p, _ := testPages(t, e)
	if got, _, err := p.open("letters"); err != nil || got != address+"/letters" || p.server != nil {
		t.Errorf("opened %q, %v; started one: %v; running at %q", got, err, p.server != nil, address)
	}
}

func TestPagesIgnoreALeftoverAddress(t *testing.T) {
	e := newCLIEnv(t, manualConfig)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "someone else") }))
	defer other.Close()
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.cfgPath), "web.json"), []byte(`{"url":"`+other.URL+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ := testPages(t, e)
	if got, _, err := p.open("letters"); err != nil || strings.HasPrefix(got, other.URL) || p.server == nil {
		t.Errorf("opened %q, %v", got, err)
	}
}

func TestStartedPageIsForThisComputerAndStops(t *testing.T) {
	p, _ := testPages(t, newCLIEnv(t, "")) // before setup too
	begun := time.Now()
	got, _, err := p.open("mail")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("started in %v", time.Since(begun))
	address := p.address
	if u, err := url.Parse(got); err != nil || u.Hostname() != "127.0.0.1" || !answers(address) {
		t.Errorf("address %q, %v", got, err)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			ip, ok := a.(*net.IPNet)
			if _, port, _ := net.SplitHostPort(strings.TrimPrefix(address, "http://")); ok && !ip.IP.IsLoopback() && ip.IP.To4() != nil && answers(net.JoinHostPort(ip.IP.String(), port)) {
				t.Error("it answers the network")
			}
		}
	}
	req, _ := http.NewRequest(http.MethodGet, got, nil)
	req.Host = "rebound.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Errorf("another host name gets %d", resp.StatusCode)
	}
	if _, _, err := p.open("settings"); err != nil || p.address != address {
		t.Errorf("a second page started another: %q, %v", p.address, err)
	}
	p.close()
	if answers(address) {
		t.Error("still answers after Claude disconnected")
	}
}

// secureRelay stands before relay as a mail server that wants TLS and the password.
func secureRelay(t *testing.T, relay *smtptest.Relay, password string) int {
	t.Helper()
	cert := httptest.NewTLSServer(nil)
	t.Cleanup(cert.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	serve := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		in := bufio.NewReader(conn)
		_, _ = io.WriteString(conn, "220 test\r\n")
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			switch word, rest, _ := strings.Cut(strings.TrimSpace(line), " "); word {
			case "EHLO":
				_, _ = io.WriteString(conn, "250-test\r\n250-STARTTLS\r\n250 AUTH PLAIN\r\n")
			case "STARTTLS":
				_, _ = io.WriteString(conn, "220 go\r\n")
				conn = tls.Server(conn, cert.TLS)
				in = bufio.NewReader(conn)
			case "AUTH":
				got, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(rest, "PLAIN "))
				if !strings.HasSuffix(string(got), "\x00"+password) {
					_, _ = io.WriteString(conn, "535 wrong\r\n")
					continue
				}
				_, _ = io.WriteString(conn, "235 ok\r\n")
				behind, err := net.Dial("tcp", net.JoinHostPort(relay.Host, strconv.Itoa(relay.Port)))
				if err != nil {
					return
				}
				defer func() { _ = behind.Close() }()
				out := bufio.NewReader(behind)
				_, _ = out.ReadString('\n') // its greeting
				go func() { _, _ = io.Copy(behind, in) }()
				_, _ = io.Copy(conn, out)
				return
			}
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// protect gives e's config an account at a mail server that wants a password,
// and a passphrase for it, which this process does not know afterwards.
func protect(t *testing.T, e *cliEnv, relay *smtptest.Relay, passphrase, password string) {
	t.Helper()
	t.Cleanup(func() { config.SetPassphrase("") })
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	cfg.Email.SMTP = config.SMTPConfig{Host: "127.0.0.1", Port: secureRelay(t, relay, password), Username: "jane", Password: password, UseTLS: &yes}
	if err := cfg.SetPassphraseProtection(passphrase); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(e.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	config.SetPassphrase("")
}

// The person types the passphrase into the page Claude's own server started;
// then that server can send, and no tool ever returned the secrets.
func TestPassphraseOnTheStartedPageLetsSendEmailWork(t *testing.T) {
	const passphrase, password = "made-up passphrase", "made-up-password"
	relay := smtptest.Start(t)
	e := newCLIEnv(t, relayConfig(relay, ""))
	protect(t, e, relay, passphrase, password)
	running := serveOn(t, e) // unlocking this one would not help Claude's server

	s, err := mcpserver.New(mcpserver.Options{ConfigPath: e.cfgPath, BrokerPath: e.brokersPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p, _ := testPages(t, e)
	s.ConnectPages(func(configPath, brokerPath string) func(string) (string, bool, error) {
		if configPath != p.configPath || brokerPath != p.brokerPath {
			t.Errorf("connected to %q, %q", configPath, brokerPath)
		}
		return p.open
	})
	ctx := context.Background()
	here, there := mcp.NewInMemoryTransports()
	ss, err := s.MCP.Connect(ctx, here, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, there, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	call := func(tool string, args map[string]any) (out map[string]any, failed bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		raw, _ := json.Marshal(res)
		for _, secret := range []string{passphrase, password} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("%s returned a secret: %s", tool, raw)
			}
		}
		out, _ = res.StructuredContent.(map[string]any)
		return out, res.IsError
	}

	plan, failed := call("prepare_batch", map[string]any{"broker_ids": []string{"acme"}})
	batch, _ := plan["batch_id"].(string)
	if failed || batch == "" {
		t.Fatalf("prepare_batch: %v", plan)
	}
	page, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = page.Close() }()
	waiting, err := page.PendingBatchApprovals()
	if err != nil || len(waiting) != 1 {
		t.Fatalf("%d waiting, %v", len(waiting), err)
	}
	if err := page.ApproveBatch(waiting[0].PlanID, "test"); err != nil {
		t.Fatal(err)
	}
	if _, failed := call("begin_batch", map[string]any{"batch_id": batch}); failed {
		t.Fatal("the approved batch did not begin")
	}
	if out, _ := call("get_overview", nil); config.PassphraseUnlocked() || out["ready_to_send"] != false {
		t.Fatalf("not locked: %v", out)
	}
	if out, failed := call("send_email", map[string]any{"batch_id": batch, "broker_id": "acme"}); !failed {
		t.Errorf("sent while locked: %v", out)
	}
	opened, failed := call("open_page", map[string]any{"page": "unlock"})
	address, _ := opened["url"].(string)
	if failed || address == "" || strings.HasPrefix(address, running) {
		t.Fatalf("open_page: %v", opened)
	}
	resp, err := http.PostForm(address, url.Values{"passphrase": {passphrase}}) //nolint:gosec // the page this test started
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !config.PassphraseUnlocked() {
		t.Fatalf("still locked after the page (%d)", resp.StatusCode)
	}
	if out, failed := call("send_email", map[string]any{"batch_id": batch, "broker_id": "acme"}); failed || out["sent"] != true {
		t.Errorf("after unlocking: %v", out)
	}
	if got := relay.Recipients(); len(got) != 1 || got[0] != "privacy@acme.example" {
		t.Errorf("sent to %v", got)
	}
	call("get_overview", nil)
	call("get_progress", nil)
}
