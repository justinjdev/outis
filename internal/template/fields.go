// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package template

import (
	"strings"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/history"
)

// LetterFields names the profile details a request letter in templateName
// carries, using the profile form's labels so the web UI can translate them.
func LetterFields(p config.Profile, templateName string, details history.Details) []string {
	p = cutTo(details, p)
	kvkk := strings.HasPrefix(templateName, "kvkk")
	var out []string
	for _, f := range []struct {
		label string
		ok    bool
	}{
		{"First Name", p.FirstName != ""},
		{"Middle Name", p.MiddleName != ""},
		{"Last Name", p.LastName != ""},
		{"Email Address", p.Email != ""},
		{"Street Address", p.Address != ""},
		{"City", p.City != ""},
		{"State", p.State != ""},
		{"ZIP", p.ZipCode != ""},
		{"Country", p.Country != ""},
		{"Phone", p.Phone != ""},
		{"Date of Birth", p.DateOfBirth != ""},
		{"Other Names", len(p.NameVariants) > 0},
		{"Other Email Addresses", len(p.AdditionalEmails) > 0},
		{"Other Phone Numbers", len(p.AdditionalPhones) > 0},
		{"Previous Addresses", len(p.PreviousAddresses) > 0},
		{"Turkish ID or passport number", kvkk && p.NationalID != ""},
		{"Nationality", kvkk && p.Nationality != ""},
	} {
		if f.ok {
			out = append(out, f.label)
		}
	}
	return out
}

// WidestFields is what the fullest of the letters to these brokers carries.
func WidestFields(o config.Options, p config.Profile, templateName string, brokers []broker.Broker) []string {
	var out []string
	for _, b := range brokers {
		if f := LetterFields(p, templateName, DetailsFor(o, p, b)); len(f) > len(out) {
			out = f
		}
	}
	return out
}
