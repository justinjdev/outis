// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package email

import (
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestReplyHeaders(t *testing.T) {
	raw := formatMessage(Message{From: "a@example.com", To: "b@example.com", Subject: "Re: x", Body: "hi",
		InReplyTo: "2@b.example", References: []string{"<1@a.example>", "<x@y>\r\nBcc: evil@example.com", "junk", "<2@b.example>"}}, "<3@a.example>", time.Now())
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Header.Get("In-Reply-To"); got != "<2@b.example>" {
		t.Errorf("In-Reply-To = %q", got)
	}
	if got := m.Header.Get("References"); got != "<1@a.example> <2@b.example>" {
		t.Errorf("References = %q", got)
	}
	if m.Header.Get("Bcc") != "" {
		t.Error("a Message-ID forged a header")
	}
	if raw := formatMessage(Message{}, "<3@a.example>", time.Now()); strings.Contains(raw, "References") || strings.Contains(raw, "In-Reply-To") {
		t.Error("a first letter has reply headers")
	}
}
