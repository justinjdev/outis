// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/smtptest"
)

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
