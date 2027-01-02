// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const operatorBrokers = `brokers:
  - {id: infopay, name: InfoPay, email: privacy@infopay.example, region: us, category: people-search}
  - {id: whitepages, name: Whitepages, email: privacy@whitepages.example, region: us, category: people-search}
  - {id: beenverified, name: BeenVerified, email: privacy@beenverified.example, region: us, category: people-search}
`

// operatorsEnv is a Texan with three letters to send, in a folder short enough
// for a socket. rateMs is the pause between letters.
func operatorsEnv(t *testing.T, relay *smtptest.Relay, rateMs string) *cliEnv {
	t.Helper()
	e := texans(t, relay, "")
	dir := shortDir(t)
	cfg, err := os.ReadFile(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(cfg), "rate_limit_ms: 1\n", "rate_limit_ms: "+rateMs+"\n", 1)
	text = strings.Replace(text, "    city: Sampleville\n    phone: 555-0100\n", "", 1) // a short question fits in the box
	e.cfgPath, e.brokersPath = filepath.Join(dir, "config.yaml"), filepath.Join(dir, "brokers.yaml")
	for path, data := range map[string]string{e.cfgPath: text, e.brokersPath: operatorBrokers} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// runningOutis is `outis serve` as a process of its own.
type runningOutis struct {
	t       *testing.T
	cmd     *exec.Cmd
	address string
	out     lockedBuffer
	ended   chan struct{}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func outisCommand(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.Command(exe, args...) //nolint:gosec // our own test binary
	cmd.Env = append(os.Environ(), reexecEnv+"=1", "HOME="+home, "USERPROFILE="+home, "OUTIS_NO_BROWSER=1")
	return cmd
}

func startOutis(t *testing.T, e *cliEnv) *runningOutis {
	t.Helper()
	port := strconv.Itoa(freeTCPPort(t))
	o := &runningOutis{t: t, address: "http://localhost:" + port, ended: make(chan struct{})}
	o.cmd = outisCommand(t, "--config", e.cfgPath, "--brokers", e.brokersPath, "serve", "--port", port)
	o.cmd.Stdout, o.cmd.Stderr = &o.out, &o.out
	if err := o.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = o.cmd.Wait(); close(o.ended) }()
	t.Cleanup(o.kill)
	waitUntil(t, "Outis runs", func() bool {
		resp, err := http.Get(o.address + "/unlock")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	})
	return o
}

// kill ends it as a crash does.
func (o *runningOutis) kill() {
	_ = o.cmd.Process.Kill()
	<-o.ended
}

func (o *runningOutis) get(path string) string {
	o.t.Helper()
	resp, err := http.Get(o.address + path)
	if err != nil {
		o.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		o.t.Fatal(err)
	}
	return string(body)
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain until %s", what)
		}
	}
}

// assistant is a client of a real `outis mcp` that answers each box with yes.
type assistant struct {
	t      *testing.T
	cs     *mcp.ClientSession
	stderr *lockedBuffer
	boxes  int
}

func startAssistant(t *testing.T, e *cliEnv, args ...string) *assistant {
	t.Helper()
	return startAssistantOf(t, e, "", args...)
}

func startAssistantOf(t *testing.T, e *cliEnv, protocol string, args ...string) *assistant {
	t.Helper()
	a := &assistant{t: t, stderr: &lockedBuffer{}}
	cmd := outisCommand(t, append([]string{"--config", e.cfgPath, "mcp", "--headless"}, args...)...)
	cmd.Stderr = a.stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "made-up", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			a.boxes++
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "Send"}}, nil
		},
	})
	cs, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatalf("%v\n%s", err, a.stderr)
	}
	a.cs = cs
	t.Cleanup(a.leave)
	return a
}

func (a *assistant) leave() { _ = a.cs.Close() }

// call returns a tool's result, or the text of its error.
func (a *assistant) call(tool string, args map[string]any) (map[string]any, string) {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := a.cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		text, _ := json.Marshal(res.Content)
		return nil, string(text)
	}
	out, _ := res.StructuredContent.(map[string]any)
	return out, ""
}

// send sends all letters, with a yes in the box.
func (a *assistant) send() {
	a.t.Helper()
	if out, problem := a.call("send_letters", nil); out["started"] != true || a.boxes != 1 {
		a.t.Fatalf("send_letters: %v %s, %d boxes", out, problem, a.boxes)
	}
}

func sentRows(t *testing.T, e *cliEnv) (sent int) {
	t.Helper()
	store, err := history.NewStore(history.DBPathFor(e.cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.GetAllRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Status == history.StatusSent {
			sent++
		}
	}
	return sent
}

// A yes given in one chat sends all its letters although the chat closes, and
// another chat and the web page see it.
func TestASendGoesOnAfterClaudeCloses(t *testing.T) {
	relay := smtptest.Start(t)
	e := operatorsEnv(t, relay, "1500")
	o := startOutis(t, e)
	one, two := startAssistant(t, e, "--profile", "default"), startAssistant(t, e, "--profile", "default")
	one.send()
	one.leave()
	waitUntil(t, "the first letter is out", func() bool { return len(relay.Recipients()) > 0 })
	if n := len(relay.Recipients()); n == 3 {
		t.Fatal("all letters were out already, so this shows nothing")
	}
	out, problem := two.call("get_letters", nil)
	if sending, _ := out["sending"].(map[string]any); sending["status"] != "running" {
		t.Errorf("the other chat sees %v %s", out["sending"], problem)
	}
	if _, problem := two.call("send_letters", nil); !strings.Contains(problem, "already running") || two.boxes != 0 {
		t.Errorf("the same again: %s, %d boxes", problem, two.boxes)
	}
	if job := o.get("/api/job/active"); !strings.Contains(job, `"running"`) {
		t.Errorf("the web page sees %s", job)
	}
	waitUntil(t, "every letter is out", func() bool { return len(relay.Recipients()) == 3 })
	waitUntil(t, "every letter is recorded", func() bool { return sentRows(t, e) == 3 })
}

// The person sends on the web page while Claude wants to send the same.
func TestClaudeWaitsForASendFromTheWebPage(t *testing.T) {
	relay := smtptest.Start(t)
	e := operatorsEnv(t, relay, "60000")
	o := startOutis(t, e)
	a := startAssistant(t, e, "--profile", "default")
	shown := regexp.MustCompile(`name="shown" value="([0-9a-f]+)"`).FindStringSubmatch(o.get("/letters"))
	if shown == nil {
		t.Fatal("the page has no send form")
	}
	resp, err := http.PostForm(o.address+"/letters", url.Values{"shown": {shown[1]}, "broker": {"infopay", "whitepages", "beenverified"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	waitUntil(t, "the web page sends", func() bool { return len(relay.Recipients()) == 1 })
	if out, problem := a.call("send_letters", nil); !strings.Contains(problem, "already running") || a.boxes != 0 {
		t.Errorf("send_letters: %v %s, %d boxes", out, problem, a.boxes)
	}
	if out, problem := a.call("send_letters", map[string]any{"stop": true}); out["stopped"] != true {
		t.Errorf("stop: %v %s", out, problem)
	}
	// The letter in hand still goes out, and the job runs until it is recorded.
	waitUntil(t, "the send has stopped", func() bool { return !strings.Contains(o.get("/api/job/active"), `"running"`) })
	if n := len(relay.Recipients()); n != 1 {
		t.Errorf("%d letters went out, want 1", n)
	}
}

func TestThePassphraseOnTheWebPageUnlocksClaude(t *testing.T) {
	const passphrase, password = "made-up passphrase", "made-up-password" //nolint:gosec // made up
	relay := smtptest.Start(t)
	e := operatorsEnv(t, relay, "1")
	protect(t, e, relay, passphrase, password)
	o := startOutis(t, e)
	a := startAssistant(t, e, "--profile", "default")
	if out, problem := a.call("send_letters", nil); !strings.Contains(problem, "unlock") || len(relay.Recipients()) != 0 {
		t.Fatalf("locked: %v %s", out, problem)
	}
	page, problem := a.call("open_page", map[string]any{"page": "unlock"})
	if page["url"] != o.address+"/unlock" || page["opened"] != false { // OUTIS_NO_BROWSER
		t.Fatalf("open_page: %v %s", page, problem)
	}
	resp, err := http.PostForm(o.address+"/unlock", url.Values{"passphrase": {passphrase}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	a.send()
	waitUntil(t, "every letter is out", func() bool { return len(relay.Recipients()) == 3 })
	a.leave()
	if seen := o.out.String() + a.stderr.String(); strings.Contains(seen, passphrase) || strings.Contains(seen, password) {
		t.Error("a secret was printed")
	}
}

// Claude stays open while Outis is not there yet, crashes and comes back.
func TestClaudeFindsOutisAgain(t *testing.T) {
	e := operatorsEnv(t, smtptest.Start(t), "1")
	a := startAssistant(t, e, "--profile", "default")
	tools := func() int {
		list, err := a.cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(list.Tools)
	}
	n := tools()
	if _, problem := a.call("get_overview", nil); n == 0 || !strings.Contains(problem, notRunning) {
		t.Fatalf("%d tools, %s", n, problem)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(e.cfgPath), "*")); len(left) != 2 {
		t.Errorf("it wrote something: %v", left)
	}
	for range 2 {
		o := startOutis(t, e)
		if out, problem := a.call("get_overview", nil); out["profile_id"] != "default" || tools() != n {
			t.Errorf("running: %v %s", out, problem)
		}
		o.kill()                                                                              // leaves its socket behind
		_, _ = a.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_overview"}) // may fail before the end is noticed
		if _, problem := a.call("get_overview", nil); !strings.Contains(problem, notRunning) {
			t.Errorf("stopped: %s", problem)
		}
	}
}

// The box works over the connection, in the protocol with questions of the
// server's own and in the newer one, also after Outis started again.
func TestTheBoxWorksOverTheConnection(t *testing.T) {
	for _, protocol := range []string{"2025-06-18", "2026-07-28"} {
		t.Run(protocol, func(t *testing.T) {
			relay := smtptest.Start(t)
			e := operatorsEnv(t, relay, "1")
			startOutis(t, e).kill()
			a := startAssistantOf(t, e, protocol, "--profile", "default")
			for i, id := range []string{"infopay", "whitepages"} {
				o := startOutis(t, e)
				if out, problem := a.call("send_letters", map[string]any{"broker_ids": []string{id}}); out["started"] != true || a.boxes != i+1 {
					t.Fatalf("%v %s, %d boxes", out, problem, a.boxes)
				}
				waitUntil(t, "the letter is recorded", func() bool { return sentRows(t, e) == i+1 })
				o.kill()
				_, _ = a.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_overview"})
			}
		})
	}
}

func TestAnUnknownProfileIsAToolError(t *testing.T) {
	e := operatorsEnv(t, smtptest.Start(t), "1")
	startOutis(t, e)
	if _, problem := startAssistant(t, e, "--profile", "nobody").call("get_overview", nil); !strings.Contains(problem, "nobody") {
		t.Errorf("unknown: %s", problem)
	}
	if out, problem := startAssistant(t, e, "--profile", "spouse").call("get_overview", nil); out["profile_id"] != "spouse" {
		t.Errorf("another person's: %v %s", out, problem)
	}
}

// Closing Outis lets the letter in hand finish and records it before the
// history closes, with an assistant still connected.
func TestClosingOutisFinishesTheLetterInHand(t *testing.T) {
	requireInterrupt(t)
	relay := smtptest.Start(t)
	e := operatorsEnv(t, relay, "1")
	held := relay.Hold(t)
	cfg, err := os.ReadFile(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.cfgPath, bytes.Replace(cfg, []byte("port: "+strconv.Itoa(relay.Port)), []byte("port: "+strconv.Itoa(held.Port)), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	o := startOutis(t, e)
	a := startAssistant(t, e, "--profile", "default")
	a.send()
	waitUntil(t, "a letter is on its way", func() bool { return held.Connections.Load() == 1 })
	if err := o.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "assistants are disconnected", func() bool { _, err := os.Lstat(linkPath(e.cfgPath)); return os.IsNotExist(err) })
	select {
	case <-o.ended:
		t.Fatal("it did not wait for the letter")
	case <-time.After(300 * time.Millisecond):
	}
	held.Release()
	select {
	case <-o.ended:
	case <-time.After(15 * time.Second):
		t.Fatal("it does not end")
	}
	if n := sentRows(t, e); n != 1 || len(relay.Data()) != 1 || strings.Contains(o.out.String(), "closed") {
		t.Errorf("%d recorded, %d sent\n%s", n, len(relay.Data()), o.out.String())
	}
}

// Another Outis on the same folder leaves the assistants to the first until that
// one ends, and a path without room for a socket costs only the assistants.
func TestOutisRunsWithoutTheLink(t *testing.T) {
	e := operatorsEnv(t, smtptest.Start(t), "1")
	first := startOutis(t, e)
	second := startOutis(t, e)
	if !strings.Contains(second.out.String(), "AI assistants can't connect to this Outis: another Outis") {
		t.Errorf("the second says %s", second.out.String())
	}
	if card := second.get("/settings"); !strings.Contains(card, "connect to this Outis: another Outis") {
		t.Error("its Settings page does not say so")
	}
	a := startAssistant(t, e, "--profile", "default")
	if page, problem := a.call("open_page", map[string]any{"page": "letters"}); page["url"] != first.address+"/letters" {
		t.Errorf("open_page: %v %s", page, problem)
	}
	first.kill()
	waitUntil(t, "the second takes over", func() bool { return strings.Contains(second.out.String(), "can connect to this Outis now") })
	if card := second.get("/settings"); !strings.Contains(card, "This Outis is ready for Claude") {
		t.Error("its Settings page does not say that it took over")
	}
	_, _ = a.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_overview"}) // may fail before the end is noticed
	if page, problem := a.call("open_page", map[string]any{"page": "letters"}); page["url"] != second.address+"/letters" {
		t.Errorf("open_page on the second: %v %s", page, problem)
	}
	second.kill()

	long := filepath.Join(shortDir(t), strings.Repeat("x", 120))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := os.ReadFile(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	e.cfgPath = filepath.Join(long, "config.yaml")
	if err := os.WriteFile(e.cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if o := startOutis(t, e); strings.Count(o.out.String(), "too long") != 1 {
		t.Errorf("it says %s", o.out.String())
	}
	if _, problem := startAssistant(t, e).call("get_status", nil); !strings.Contains(problem, "too long") {
		t.Errorf("the assistant hears %s", problem)
	}
}

func TestChromePathNeedsTheDemo(t *testing.T) {
	e := newCLIEnv(t, manualConfig)
	if _, err := e.run(t, "", "mcp", "--chrome-path", "/made/up"); err == nil || !strings.Contains(err.Error(), "--demo") {
		t.Errorf("%v", err)
	}
}
