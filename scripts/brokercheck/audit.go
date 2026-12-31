// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justinjdev/outis/internal/broker"
)

type auditVerdict string

const (
	verdictAlive       auditVerdict = "alive"
	verdictEmailDead   auditVerdict = "email-dead"
	verdictWebsiteDead auditVerdict = "website-dead"
	verdictUnknown     auditVerdict = "unknown"
	verdictSkipped     auditVerdict = "skipped"
)

// auditChecker is the network-touching part of the audit, injected so tests
// can exercise the verdict logic in auditOne without making real DNS/HTTP
// calls.
type auditChecker struct {
	lookupMX   func(domain string) ([]*net.MX, error)
	lookupHost func(domain string) ([]string, error)
	httpHead   func(url string) (*http.Response, error)
}

// A browser User-Agent, because plenty of brokers' WAFs reject Go's default
// "Go-http-client/2.0" outright. Anything that still blocks us is reported as
// "unknown", never as evidence the broker is gone.
const auditUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"

// auditCheckerFor builds the checker audit uses; tests swap in a
// stub so they don't hit DNS or the network.
var auditCheckerFor = newAuditChecker

func newAuditChecker(timeout time.Duration) *auditChecker {
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return &auditChecker{
		lookupMX:   net.LookupMX,
		lookupHost: net.LookupHost,
		httpHead: func(url string) (*http.Response, error) {
			// HEAD first (cheap), then GET on failure: a fair number of sites
			// never implement HEAD and drop the connection rather than answering
			// 405, which is indistinguishable from being dead.
			for _, method := range []string{http.MethodHead, http.MethodGet} {
				req, err := http.NewRequest(method, url, nil)
				if err != nil {
					return nil, err
				}
				req.Header.Set("User-Agent", auditUserAgent)
				req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
				resp, err := client.Do(req)
				if err == nil {
					return resp, nil
				}
				if method == http.MethodGet {
					return nil, err
				}
			}
			return nil, nil // unreachable: the loop always returns
		},
	}
}

type auditResult struct {
	broker  broker.Broker
	verdict auditVerdict
	// noChannel: dead email, unreachable website and no opt-out URL, so --fix
	// would leave the entry with no way to contact the broker.
	noChannel bool
}

// audit checks every broker of the list at path. With fix it blanks the dead
// addresses and saves the file.
func audit(path string, timeout time.Duration, failOnDead, fix bool) error {
	db, err := broker.LoadFromFile(path)
	if err != nil {
		return err
	}
	fmt.Printf("Auditing %d broker(s) in %s\n", len(db.Brokers), path)
	results := auditConcurrently(db.Brokers, auditCheckerFor(timeout), 20)
	printAuditResults(results)

	if fix {
		cleared := applyAuditFix(db, results)
		if cleared > 0 {
			if err := db.SaveWithBackup(path); err != nil {
				return fmt.Errorf("failed to save %s: %w", path, err)
			}
			fmt.Printf("\nCleared %d dead email address(es) in %s (entries kept, backup at %s.bak)\n", cleared, path, path)
		} else {
			fmt.Println("\nNothing to fix: no dead email domains.")
		}
	}

	if failOnDead {
		// fail on email-dead only: website-dead can't tell "gone" from "blocks CI",
		// so failing on it makes an alarm that always fires
		dead := 0
		for _, r := range results {
			if r.verdict == verdictEmailDead {
				dead++
			}
		}
		if dead > 0 {
			return fmt.Errorf("%d broker(s) have a dead email domain, see the list above", dead)
		}
	}
	return nil
}

// applyAuditFix blanks the email of every broker the audit found to have a
// dead mail domain (email-dead only - website verdicts are never acted on),
// keeping the row and recording a dated note. Returns how many were cleared.
func applyAuditFix(db *broker.BrokerDatabase, results []auditResult) int {
	cleared := 0
	for _, r := range results {
		if r.verdict != verdictEmailDead || r.broker.Email == "" {
			continue
		}
		if db.MarkEmailUnreachable(r.broker.Email, "brokercheck: MX and host lookup both failed") != nil {
			cleared++
		}
	}
	return cleared
}

// auditConcurrently runs auditOne for each broker with a bounded worker
// pool: checking 1,000+ brokers one at a time over DNS/HTTP would be slow.
func auditConcurrently(targets []broker.Broker, checker *auditChecker, workers int) []auditResult {
	results := make([]auditResult, len(targets))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, b := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, b broker.Broker) {
			defer wg.Done()
			defer func() { <-sem }()
			r := auditResult{broker: b, verdict: auditOne(b, checker)}
			// auditOne stops at email-dead; check the site too so entries
			// with nothing left get reported.
			if r.verdict == verdictEmailDead && b.OptOutURL == "" && b.Website != "" {
				r.noChannel = checkWebsiteVerdict(b.Website, checker) == verdictWebsiteDead
			}
			results[i] = r
		}(i, b)
	}
	wg.Wait()
	return results
}

// auditOne classifies a single broker. email-dead takes priority over the
// website verdict when both are checked - a dead email address is the more
// actionable, more certain signal (an unreachable send target) than a
// website that merely failed to respond to a headless HEAD request.
func auditOne(b broker.Broker, checker *auditChecker) auditVerdict {
	hasEmail := b.Email != ""
	hasWebsite := b.Website != ""

	if !hasEmail && !hasWebsite {
		return verdictSkipped
	}

	emailVerdict := verdictAlive
	if hasEmail {
		emailVerdict = checkEmailVerdict(b.Email, checker)
		if emailVerdict == verdictEmailDead {
			return verdictEmailDead
		}
	}

	if hasWebsite {
		return checkWebsiteVerdict(b.Website, checker)
	}

	// Email present, no website to check.
	return emailVerdict
}

// checkEmailVerdict is verdictEmailDead only when DNS says the domain has
// neither MX nor address records; a timeout or SERVFAIL is verdictUnknown.
func checkEmailVerdict(email string, checker *auditChecker) auditVerdict {
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return verdictEmailDead // malformed - can't be a valid mail destination regardless of DNS
	}
	domain := email[at+1:]

	mxs, mxErr := checker.lookupMX(domain)
	if mxErr == nil && len(mxs) > 0 {
		// null MX (RFC 7505, a lone ".") explicitly refuses mail: dead, not unknown
		if len(mxs) == 1 && (mxs[0].Host == "." || mxs[0].Host == "") {
			return verdictEmailDead
		}
		return verdictAlive
	}
	// Some domains route mail without a dedicated MX record (implicit MX
	// via the A/AAAA record) - only call it dead if both lookups fail.
	hosts, hostErr := checker.lookupHost(domain)
	if hostErr == nil && len(hosts) > 0 {
		return verdictAlive
	}
	if dnsNotFound(mxErr) && dnsNotFound(hostErr) {
		return verdictEmailDead
	}
	return verdictUnknown
}

// dnsNotFound reports whether a lookup that returned nothing means "no such
// record" (nil error, or NXDOMAIN/no data) rather than a failed lookup.
func dnsNotFound(err error) bool {
	var dnsErr *net.DNSError
	return err == nil || (errors.As(err, &dnsErr) && dnsErr.IsNotFound)
}

func checkWebsiteVerdict(website string, checker *auditChecker) auditVerdict {
	resp, err := checker.httpHead(website)
	if err != nil {
		// Transport errors are "gone" only if DNS no longer resolves; brokers
		// routinely block CI ranges (73 false positives vs 1 real on the first run).
		if host := hostOf(website); host != "" {
			if addrs, lookupErr := checker.lookupHost(host); lookupErr == nil && len(addrs) > 0 {
				return verdictUnknown
			}
		}
		return verdictWebsiteDead
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return verdictAlive
	}
	// Many privacy/opt-out pages block bot/headless requests (403, etc.) -
	// that's not evidence the broker is gone, just an inconclusive check.
	return verdictUnknown
}

// hostOf extracts the hostname from a broker's website URL, empty if unparseable.
func hostOf(website string) string {
	u, err := url.Parse(website)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func printAuditResults(results []auditResult) {
	counts := map[auditVerdict]int{}
	var emailDead, websiteDead, noChannel []string
	for _, r := range results {
		counts[r.verdict]++
		if r.noChannel {
			noChannel = append(noChannel, r.broker.ID)
		}
		switch r.verdict {
		case verdictEmailDead:
			emailDead = append(emailDead, r.broker.ID)
		case verdictWebsiteDead:
			websiteDead = append(websiteDead, r.broker.ID)
		}
	}

	fmt.Println()
	fmt.Printf("✓ alive: %d\n", counts[verdictAlive])
	fmt.Printf("✗ email-dead: %d\n", counts[verdictEmailDead])
	fmt.Printf("✗ website-dead: %d\n", counts[verdictWebsiteDead])
	fmt.Printf("? unknown: %d\n", counts[verdictUnknown])
	fmt.Printf("- skipped: %d\n", counts[verdictSkipped])

	if len(emailDead) > 0 {
		slices.Sort(emailDead)
		fmt.Println()
		fmt.Println("Email domain appears dead (MX and host lookup both failed):")
		for _, id := range emailDead {
			fmt.Printf("  - %s\n", id)
		}
	}
	if len(noChannel) > 0 {
		slices.Sort(noChannel)
		fmt.Println()
		fmt.Println("No working channel left (dead email, unreachable website, no opt-out URL) - consider removing:")
		for _, id := range noChannel {
			fmt.Printf("  - %s\n", id)
		}
	}
	if len(websiteDead) > 0 {
		slices.Sort(websiteDead)
		fmt.Println()
		fmt.Println("Website appears unreachable:")
		for _, id := range websiteDead {
			fmt.Printf("  - %s\n", id)
		}
	}
}
