// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/drumandbytes/delistd/internal/fsutil"
)

// serve --https uses a certificate Outis makes for itself. No authority vouches
// for it, so each browser warns once; the traffic is encrypted all the same.

const (
	certFile  = "web-cert.pem" // the certificate and its key
	certDays  = 800            // Apple refuses more than 825
	certRenew = 30 * 24 * time.Hour
)

// certificate is the one kept in dir, or a new one when there is none, it is
// damaged, or it is about to expire.
func certificate(dir string, now time.Time) (*tls.Certificate, error) {
	path := filepath.Join(dir, certFile)
	if c, err := tls.LoadX509KeyPair(path, path); err == nil {
		if x, err := x509.ParseCertificate(c.Certificate[0]); err == nil && now.Before(x.NotAfter.Add(-certRenew)) {
			return &c, nil
		}
	}
	data, err := newCertificate(now)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(path, data, 0o600); err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(data, data)
	return &c, err
}

func newCertificate(now time.Time) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	names := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		names = append(names, h)
		if !strings.Contains(h, ".") {
			names = append(names, h+".local")
		}
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Outis"}, DNSNames: names,
		IPAddresses: append([]net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, localIPs()...),
		NotBefore:   now.Add(-time.Hour), NotAfter: now.Add(certDays * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	_ = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	_ = pem.Encode(&out, &pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return out.Bytes(), nil
}

// localIPs are this machine's addresses on the local network, IPv4 first.
func localIPs() []net.IP {
	addrs, _ := net.InterfaceAddrs()
	var v4, v6 []net.IP
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || !n.IP.IsGlobalUnicast() || !isPrivateOrLocalIP(n.IP) {
			continue
		}
		if n.IP.To4() != nil {
			v4 = append(v4, n.IP)
		} else {
			v6 = append(v6, n.IP)
		}
	}
	return append(v4, v6...)
}

// tlsConfig serves the certificate and looks once a day whether to renew it, so
// a server that runs for years never serves an expired one.
func (s *Server) tlsConfig() (*tls.Config, error) {
	cert, err := certificate(s.dataDir, time.Now())
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	checked := time.Now()
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if now := time.Now(); now.Sub(checked) > 24*time.Hour {
			checked = now
			if c, err := certificate(s.dataDir, now); err == nil {
				cert = c
			} else {
				log.Printf("Could not renew the certificate: %v", err)
			}
		}
		return cert, nil
	}}, nil
}

// redirectToHTTPS sends plain HTTP visitors to the same page on the HTTPS port.
func (s *Server) redirectToHTTPS() http.Handler {
	return s.requireAllowedHost(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		http.Redirect(w, r, "https://"+hostPort(strings.Trim(host, "[]"), s.port, 443)+r.URL.RequestURI(), http.StatusPermanentRedirect) //nolint:gosec // requireAllowedHost has checked the host
	}))
}

// hostPort leaves out the port a browser assumes anyway.
func hostPort(host string, port, usual int) string {
	if port != usual {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// address is where to open the web UI: this computer's name for itself, or its
// first address on the network when others can reach it.
func (s *Server) address() string {
	host := "localhost"
	if ips := localIPs(); !IsLoopbackListen(s.ListenHost) && len(ips) > 0 {
		host = ips[0].String()
	}
	if s.HTTPS {
		return "https://" + hostPort(host, s.port, 443)
	}
	return "http://" + hostPort(host, s.port, 80)
}
