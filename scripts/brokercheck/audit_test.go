// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
)

func stubChecker(mxOK, hostOK, headStatus int, headErr error) *auditChecker {
	return &auditChecker{
		lookupMX: func(domain string) ([]*net.MX, error) {
			if mxOK == 0 {
				return nil, nil
			}
			return []*net.MX{{Host: "mail." + domain}}, nil
		},
		lookupHost: func(domain string) ([]string, error) {
			if hostOK == 0 {
				return nil, nil
			}
			return []string{"1.2.3.4"}, nil
		},
		httpHead: func(url string) (*http.Response, error) {
			if headErr != nil {
				return nil, headErr
			}
			return &http.Response{StatusCode: headStatus, Body: http.NoBody}, nil
		},
	}
}

func TestAuditOneAliveWhenMXAndWebsiteOK(t *testing.T) {
	b := broker.Broker{ID: "spokeo", Email: "privacy@spokeo.com", Website: "https://spokeo.com"}
	checker := stubChecker(1, 0, 200, nil)

	if got := auditOne(b, checker); got != verdictAlive {
		t.Errorf("auditOne() = %q, want %q", got, verdictAlive)
	}
}

func TestAuditOneEmailDeadWhenMXAndHostBothFail(t *testing.T) {
	b := broker.Broker{ID: "spokeo", Email: "privacy@spokeo.com", Website: "https://spokeo.com"}
	checker := stubChecker(0, 0, 200, nil)

	if got := auditOne(b, checker); got != verdictEmailDead {
		t.Errorf("auditOne() = %q, want %q", got, verdictEmailDead)
	}
}

// A DNS timeout or SERVFAIL says nothing about the domain; only NXDOMAIN/no data is dead.
func TestAuditOneEmailUnknownOnDNSFailure(t *testing.T) {
	b := broker.Broker{ID: "slowdns", Email: "privacy@slowdns.example"}
	checker := stubChecker(0, 0, 200, nil)
	timeout := &net.DNSError{Err: "i/o timeout", Name: "slowdns.example", IsTimeout: true}
	checker.lookupMX = func(string) ([]*net.MX, error) { return nil, timeout }
	checker.lookupHost = func(string) ([]string, error) { return nil, timeout }
	if got := auditOne(b, checker); got != verdictUnknown {
		t.Errorf("auditOne() = %q, want %q", got, verdictUnknown)
	}

	gone := &net.DNSError{Err: "no such host", Name: "slowdns.example", IsNotFound: true}
	checker.lookupMX = func(string) ([]*net.MX, error) { return nil, gone }
	checker.lookupHost = func(string) ([]string, error) { return nil, gone }
	if got := auditOne(b, checker); got != verdictEmailDead {
		t.Errorf("auditOne() = %q, want %q", got, verdictEmailDead)
	}
}

func TestAuditOneEmailAliveViaHostFallbackWhenNoMX(t *testing.T) {
	b := broker.Broker{ID: "spokeo", Email: "privacy@spokeo.com"}
	checker := stubChecker(0, 1, 200, nil)

	if got := auditOne(b, checker); got != verdictAlive {
		t.Errorf("auditOne() = %q, want %q (host lookup should be a valid fallback when MX is absent)", got, verdictAlive)
	}
}

func TestAuditOneWebsiteDeadOnConnectionError(t *testing.T) {
	b := broker.Broker{ID: "spokeo", Email: "privacy@spokeo.com", Website: "https://gone.example"}
	checker := stubChecker(1, 0, 0, errConnRefused)

	if got := auditOne(b, checker); got != verdictWebsiteDead {
		t.Errorf("auditOne() = %q, want %q", got, verdictWebsiteDead)
	}
}

// A lone "." MX (RFC 7505) accepts no mail; Go returns it as a normal record,
// so a naive len(mxs) > 0 would call it live.
func TestAuditOneEmailDeadOnNullMX(t *testing.T) {
	b := broker.Broker{ID: "nomail", Email: "privacy@nomail.example", Website: "https://nomail.example"}
	checker := stubChecker(1, 0, 200, nil)
	checker.lookupMX = func(domain string) ([]*net.MX, error) {
		return []*net.MX{{Host: ".", Pref: 0}}, nil
	}

	if got := auditOne(b, checker); got != verdictEmailDead {
		t.Errorf("auditOne() = %q, want %q (a null MX is an explicit refusal of mail)", got, verdictEmailDead)
	}
}

func TestAuditOneWebsiteUnknownWhenHostStillResolves(t *testing.T) {
	b := broker.Broker{ID: "veromi", Email: "privacy@veromi.net", Website: "https://www.veromi.net"}
	checker := stubChecker(1, 1, 0, errConnRefused)

	if got := auditOne(b, checker); got != verdictUnknown {
		t.Errorf("auditOne() = %q, want %q (a resolving host that refuses us is inconclusive, not dead)", got, verdictUnknown)
	}
}

func TestAuditOneWebsiteUnknownOnNon2xxStatus(t *testing.T) {
	b := broker.Broker{ID: "spokeo", Email: "privacy@spokeo.com", Website: "https://spokeo.com"}
	checker := stubChecker(1, 0, 403, nil)

	if got := auditOne(b, checker); got != verdictUnknown {
		t.Errorf("auditOne() = %q, want %q (a 403 shouldn't be treated as dead - many privacy pages block headless requests)", got, verdictUnknown)
	}
}

func TestAuditOneSkippedWhenNoEmailOrWebsite(t *testing.T) {
	b := broker.Broker{ID: "no-contact"}
	checker := stubChecker(1, 1, 200, nil)

	if got := auditOne(b, checker); got != verdictSkipped {
		t.Errorf("auditOne() = %q, want %q", got, verdictSkipped)
	}
}

func TestAuditOneEmailDeadTakesPriorityOverWebsiteDead(t *testing.T) {
	// Both signals point to "gone" - email-dead is the one that should be
	// reported (it's the more actionable, more certain signal).
	b := broker.Broker{ID: "spokeo", Email: "privacy@spokeo.com", Website: "https://spokeo.com"}
	checker := stubChecker(0, 0, 0, errConnRefused)

	if got := auditOne(b, checker); got != verdictEmailDead {
		t.Errorf("auditOne() = %q, want %q", got, verdictEmailDead)
	}
}

func TestAuditOneMalformedEmailIsDead(t *testing.T) {
	b := broker.Broker{ID: "bad-email", Email: "not-an-email"}
	checker := stubChecker(1, 1, 200, nil)

	if got := auditOne(b, checker); got != verdictEmailDead {
		t.Errorf("auditOne() = %q, want %q for an email with no @", got, verdictEmailDead)
	}
}

func TestApplyAuditFixOnlyClearsEmailDead(t *testing.T) {
	db := &broker.BrokerDatabase{Brokers: []broker.Broker{
		{ID: "dead", Email: "privacy@dead.example", Notes: "old"},
		{ID: "alive", Email: "privacy@alive.example"},
		{ID: "site-dead", Email: "privacy@sitedead.example", Website: "https://sitedead.example"},
	}}
	results := []auditResult{
		{broker: db.Brokers[0], verdict: verdictEmailDead},
		{broker: db.Brokers[1], verdict: verdictAlive},
		{broker: db.Brokers[2], verdict: verdictWebsiteDead},
	}

	if n := applyAuditFix(db, results); n != 1 {
		t.Fatalf("applyAuditFix cleared %d, want 1", n)
	}
	if db.FindByID("dead").Email != "" {
		t.Error("email-dead broker should have its email cleared")
	}
	if !strings.Contains(db.FindByID("dead").Notes, "old") || !strings.Contains(db.FindByID("dead").Notes, "undeliverable") {
		t.Errorf("expected a dated note appended to the existing one, got %q", db.FindByID("dead").Notes)
	}
	if db.FindByID("alive").Email == "" || db.FindByID("site-dead").Email == "" {
		t.Error("only email-dead entries should be touched")
	}
}

type connRefusedErr struct{}

func (connRefusedErr) Error() string { return "connection refused" }

var errConnRefused = connRefusedErr{}

func TestAuditConcurrentlyFlagsNoChannel(t *testing.T) {
	targets := []broker.Broker{
		{ID: "gone", Email: "a@gone.test", Website: "https://gone.test"},
		{ID: "has-portal", Email: "a@portal.test", Website: "https://portal.test", OptOutURL: "https://portal.test/optout"},
	}
	// MX/host lookups and HEAD all fail: both are email-dead, but only the
	// one without an opt-out URL has nothing left.
	results := auditConcurrently(targets, stubChecker(0, 0, 0, errConnRefused), 2)
	if !results[0].noChannel {
		t.Error("gone: want noChannel")
	}
	if results[1].noChannel {
		t.Error("has-portal: opt-out URL remains, want !noChannel")
	}
}

// The real checker falls back to GET when a site drops HEAD.
func TestAuditCheckerHeadFallsBackToGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	resp, err := newAuditChecker(5 * time.Second).httpHead(srv.URL)
	if err != nil || resp.StatusCode != http.StatusOK || resp.Request.Method != http.MethodGet {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
	_ = resp.Body.Close()
	if _, err := newAuditChecker(time.Second).httpHead("http://127.0.0.1:1"); err == nil {
		t.Error("unreachable site: no error")
	}
	if _, err := newAuditChecker(time.Second).httpHead("://bad"); err == nil {
		t.Error("bad URL: no error")
	}
}

func TestAuditCommand(t *testing.T) {
	orig := auditCheckerFor
	t.Cleanup(func() { auditCheckerFor = orig })
	auditCheckerFor = func(time.Duration) *auditChecker { return stubChecker(0, 0, 0, errors.New("refused")) }

	path := filepath.Join(t.TempDir(), "brokers.yaml")
	list := "brokers:\n  - {id: a, name: A, email: a@a.example, region: eu}\n  - {id: b, name: B, email: b@b.example, region: us}\n"
	if err := os.WriteFile(path, []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"audit", "--file", path, "--fail-on-dead"}); err == nil || !strings.Contains(err.Error(), "2 broker(s) have a dead email domain") {
		t.Errorf("--fail-on-dead: %v", err)
	}
	if err := run([]string{"audit", "--file", path, "--timeout", "20", "--fix"}); err != nil {
		t.Fatal(err)
	}
	db, err := broker.LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range db.Brokers {
		if b.Email != "" {
			t.Errorf("--fix left the dead address of %s", b.ID)
		}
	}
	if err := run([]string{"audit", "--file", path, "--fix", "--fail-on-dead"}); err != nil {
		t.Errorf("second --fix: %v", err)
	}
	if err := run([]string{"audit", "--file", filepath.Join(t.TempDir(), "nope.yaml"), "--fix"}); err == nil {
		t.Error("--fix without a broker file succeeded")
	}
}

func TestValidate(t *testing.T) {
	if err := run([]string{"validate"}); err != nil {
		t.Errorf("the lists in data/: %v", err)
	}
	path := filepath.Join(t.TempDir(), "short.yaml")
	if err := os.WriteFile(path, []byte("brokers:\n  - {id: a, name: A, region: eu}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"validate", path}, {"validate", path + ".missing"}, {"validate", "a", "b"}, {"audit", "extra"}, {"nope"}, nil} {
		if err := run(args); err == nil {
			t.Errorf("run(%q) succeeded", args)
		}
	}
}
