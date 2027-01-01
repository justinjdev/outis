// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func leaf(t *testing.T, c *tls.Certificate) *x509.Certificate {
	t.Helper()
	x, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestCertificateIsKeptUntilItIsNearlyOver(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	first, err := certificate(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	x := leaf(t, first)
	if err := x.VerifyHostname("localhost"); err != nil {
		t.Error(err)
	}
	if err := x.VerifyHostname("127.0.0.1"); err != nil {
		t.Error(err)
	}
	if days := x.NotAfter.Sub(x.NotBefore).Hours() / 24; days > 825 { // Apple refuses longer ones
		t.Errorf("valid for %.0f days", days)
	}
	if fi, err := os.Stat(filepath.Join(dir, certFile)); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("certificate file: %v, %v", fi, err)
	}
	// a new certificate means a new browser warning on every device
	again, err := certificate(dir, now.AddDate(1, 0, 0))
	if err != nil || leaf(t, again).SerialNumber.Cmp(x.SerialNumber) != 0 {
		t.Errorf("it was replaced early (%v)", err)
	}
	late, err := certificate(dir, x.NotAfter.AddDate(0, 0, -10))
	if err != nil || leaf(t, late).SerialNumber.Cmp(x.SerialNumber) == 0 {
		t.Errorf("it was not renewed (%v)", err)
	}
	if err := os.WriteFile(filepath.Join(dir, certFile), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := certificate(dir, now); err != nil {
		t.Errorf("a damaged file is not replaced: %v", err)
	}
}

func TestStartWithHTTPS(t *testing.T) {
	stubOpenBrowser(t)
	s := smokeServer(t)
	s.dataDir = t.TempDir()
	s.ListenHost, s.HTTPS = "0.0.0.0", true
	s.port, s.RedirectPort = freePort(t), freePort(t)
	connsEnded := connsEnd(t, s)
	done := make(chan error, 1)
	go func() { done <- s.Start() }()

	client := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // the test server's own certificate
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	get := func(url string) *http.Response {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			resp, err := client.Get(url)
			if err == nil {
				_ = resp.Body.Close()
				return resp
			}
			if time.Now().After(deadline) {
				t.Fatalf("GET %s: %v", url, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	secure := "https://localhost:" + strconv.Itoa(s.port)
	if resp := get(secure + "/"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Errorf("GET / = %d to %q, want the login", resp.StatusCode, resp.Header.Get("Location"))
	}
	plain := "http://localhost:" + strconv.Itoa(s.RedirectPort)
	if resp := get(plain + "/letters?x=1"); resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != secure+"/letters?x=1" {
		t.Errorf("plain HTTP = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	req, _ := http.NewRequest(http.MethodGet, plain, nil)
	req.Host = "evil.example"
	if resp, err := client.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("another Host is redirected: %v %v", resp, err)
	} else {
		_ = resp.Body.Close()
	}

	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	connsEnded()
	if err := <-done; err != nil {
		t.Errorf("Start = %v", err)
	}
}

func TestStartRefusesTheNetworkWithoutAWorkingLogin(t *testing.T) {
	s := smokeServer(t)
	s.dataDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(s.dataDir, loginFile), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.port, s.ListenHost = freePort(t), "0.0.0.0"
	if err := s.Start(); err == nil || !strings.Contains(err.Error(), loginFile) {
		t.Errorf("Start = %v", err)
	}
}
