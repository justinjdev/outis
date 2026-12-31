// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"testing"
)

// The stored password of such an account is a Microsoft token: no command or
// page may try it as a password.
func TestARemovedMicrosoftSignInIsRefused(t *testing.T) {
	smtp := EmailConfig{From: "jane@outlook.com", SMTP: SMTPConfig{Host: "smtp-mail.outlook.com", Port: 587, Username: "jane@outlook.com", Auth: "oauth2", Password: "token"}}
	if err := validateEmailConfig(smtp); !errors.Is(err, errNoOAuth) {
		t.Errorf("sending: %v", err)
	}
	in := InboxConfig{Enabled: true, Server: "outlook.office365.com", Port: 993, Email: "jane@outlook.com", Auth: "oauth2", Password: "token"}
	if err := validateInboxConfig(in); !errors.Is(err, errNoOAuth) {
		t.Errorf("reading: %v", err)
	}
}
