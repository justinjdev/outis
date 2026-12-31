// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
)

// mailForm is what partials/mail-account.html posts. The provider preset only
// prefills fields; the posted host/port win, so "custom" needs no special case.
type mailForm struct {
	Provider string
	Address  string
	Username string // login; "" = Address (SES's SMTP user isn't an address)
	Password string
	SMTPHost string
	SMTPPort int
	IMAPHost string
	IMAPPort int
	// NoTLS is a relay on this machine without login or encryption
	// (use_tls: false). tlsSeen says the posted form had the checkbox, so a
	// post without it leaves the saved setting alone.
	NoTLS, tlsSeen bool
}

func readMailForm(r *http.Request) mailForm {
	f := mailForm{
		Provider: strings.TrimSpace(r.FormValue("mail_provider")),
		Address:  strings.TrimSpace(r.FormValue("mail_address")),
		Username: strings.TrimSpace(r.FormValue("mail_username")),
		Password: strings.TrimSpace(r.FormValue("mail_password")),
		SMTPHost: strings.TrimSpace(r.FormValue("smtp_host")),
		IMAPHost: strings.TrimSpace(r.FormValue("imap_host")),
	}
	f.SMTPPort, _ = strconv.Atoi(strings.TrimSpace(r.FormValue("smtp_port")))
	f.IMAPPort, _ = strconv.Atoi(strings.TrimSpace(r.FormValue("imap_port")))
	if f.Username == "" {
		f.Username = f.Address
	}
	f.fillServers() // without JS the server fields stay empty
	if r.FormValue("smtp_tls_seen") != "" {
		f.tlsSeen, f.NoTLS = true, r.FormValue("smtp_tls") == ""
	}
	if f.NoTLS {
		f.Username, f.Password = "", "" // config.yaml refuses a login without encryption
	}
	return f
}

// fillServers fills empty server fields from the provider preset, so a form without JS still ends up with hosts.
func (f *mailForm) fillServers() {
	p, ok := config.ProviderByID(f.Provider)
	if !ok {
		return
	}
	if f.SMTPHost == "" {
		f.SMTPHost, f.SMTPPort = p.SMTPHost, p.SMTPPort
	}
	if f.IMAPHost == "" {
		f.IMAPHost, f.IMAPPort = p.IMAPHost, p.IMAPPort
	}
}

// mailFormFromConfig refills the form from a saved account (either may be zero).
func mailFormFromConfig(e config.EmailConfig, in *config.InboxConfig) mailForm {
	f := mailForm{Address: e.From, Username: e.SMTP.Username, SMTPHost: e.SMTP.Host, SMTPPort: e.SMTP.Port}
	f.NoTLS = !e.SMTP.TLS()
	if in != nil {
		inbox := *in
		config.ApplyInboxDefaults(&inbox) // provider-only blocks have no server yet
		f.IMAPHost, f.IMAPPort = inbox.Server, inbox.Port
		if f.Address == "" {
			f.Address, f.Username = in.Email, in.Email
		}
		if _, ok := config.ProviderByID(in.Provider); ok && e.SMTP.Host == "" {
			f.Provider = in.Provider
		}
	}
	return f
}

func (f mailForm) emailConfig() config.EmailConfig {
	e := config.EmailConfig{
		From: f.Address,
		SMTP: config.SMTPConfig{
			Host:     f.SMTPHost,
			Port:     f.SMTPPort,
			Username: f.Username,
			Password: f.Password,
		},
	}
	if f.NoTLS {
		off := false
		e.SMTP.UseTLS = &off
	}
	return e
}

// inboxConfig is nil for send-only accounts (SES).
func (f mailForm) inboxConfig() *config.InboxConfig {
	if f.IMAPHost == "" {
		return nil
	}
	inbox := &config.InboxConfig{
		Enabled:  true,
		Provider: presetID(f.Provider),
		Server:   f.IMAPHost,
		Port:     f.IMAPPort,
		Email:    f.Username,
		Password: f.Password,
	}
	config.ApplyInboxDefaults(inbox)
	return inbox
}

// mailFormView is the partial's data. Mode is "smtp", "imap" or "both".
type mailFormView struct {
	Mode                string
	Provider            string
	Address             string
	Username            string
	PasswordPlaceholder string
	SMTPHost            string
	SMTPPort            int
	IMAPHost            string
	IMAPPort            int
	Errors              map[string]string
	Providers           []config.Provider
	NoTLS               bool // sending through a local relay without login or encryption
}

func newMailFormView(mode string, f mailForm, errors map[string]string) mailFormView {
	if f.Provider == "" {
		f.Provider = config.ProviderIDForHosts(f.SMTPHost, f.IMAPHost)
	}
	f.fillServers()
	username := f.Username
	if strings.EqualFold(username, f.Address) {
		username = "" // only show a login that differs from the address
	}
	return mailFormView{
		Mode: mode, Provider: f.Provider, Address: f.Address, Username: username,
		SMTPHost: f.SMTPHost, SMTPPort: f.SMTPPort, IMAPHost: f.IMAPHost, IMAPPort: f.IMAPPort,
		Errors: errors, Providers: config.Providers,
		NoTLS: f.NoTLS,
	}
}

// keepStored reuses the saved secret when the form left it blank for the same
// login on the same server(s), never one from a removed Microsoft sign-in
// (auth), which holds a token and not a password. sameServer guards
// against a blank-password post that points the saved secret at another host.
func (f *mailForm) keepStored(user, secret, auth string, sameServer bool) {
	if f.Password != "" || auth != "" || !sameServer || !strings.EqualFold(f.Username, user) {
		return
	}
	f.Password = secret
}

func sameServer(host string, port int, savedHost string, savedPort int) bool {
	return strings.EqualFold(host, savedHost) && port == savedPort
}

// validate checks the fields Mode needs; keys match the partial's inputs.
func (f mailForm) validate(mode string, requirePassword bool) map[string]string {
	errors := make(map[string]string)
	if f.NoTLS && mode == "smtp" {
		requirePassword = false // a relay without encryption takes no login
	}
	if f.Address == "" {
		errors["mail_address"] = "Email address is required"
	} else if email.ValidateEmail(f.Address) != nil {
		errors["mail_address"] = "Please enter a valid email address"
	}
	if requirePassword && f.Password == "" {
		errors["mail_password"] = "Password is required"
	}
	if mode != "imap" && (f.SMTPHost == "" || f.SMTPPort <= 0) {
		errors["smtp_host"] = "SMTP server and port are required"
	}
	if mode == "imap" && (f.IMAPHost == "" || f.IMAPPort <= 0) {
		errors["imap_host"] = "IMAP server and port are required (this provider has no inbox access)"
	}
	return errors
}

// presetID drops "custom" (and unknown ids) so the saved inbox only names a
// real preset.
func presetID(id string) string {
	if p, ok := config.ProviderByID(id); ok && p.IMAPHost != "" {
		return p.ID
	}
	return ""
}
