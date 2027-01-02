// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"html/template"
	"strings"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
)

// The forms are described as data and drawn by partials/field.html, so a
// field is declared once (what it is called, how it validates, what it hints)
// and every form that shows it looks the same.

type selectOption struct {
	Value, Label string
	Selected     bool
}

type formField struct {
	Name, Label, Type, Value, Placeholder, Autocomplete string
	Required                                            bool
	Hint, HintClass                                     string
	Error                                               string
	Attrs                                               template.HTMLAttr // other attributes, as written
	Span                                                string            // class of the field's wrapper
	Rows                                                int               // > 0 makes it a textarea
	Options                                             []selectOption    // non-empty makes it a select
}

// formRow is fields side by side in a grid; an empty Class draws them one
// below the other.
type formRow struct {
	Class  string
	Fields []formField
}

type introLine struct {
	Class, Text string
	English     bool // not in the translation catalogs
}

// formBlock is a group of rows, optionally set off by a rule and an intro.
type formBlock struct {
	Class     string // the block's wrapper; empty for none
	Intro     []introLine
	BodyClass string // wrapper around the rows; empty for none
	Rows      []formRow
}

const (
	hintClass  = "mt-1 text-sm text-muted"
	hintSmall  = "mt-1 text-xs text-muted"
	ruledBlock = "pt-6 border-t"
)

// lines is how a textarea shows a list: one entry per line, each ended by a newline.
func lines(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return strings.Join(items, "\n") + "\n"
}

// profileForm lays out the profile fields for a form, filled from p and
// flagged with errs (field name to message). errs may be nil. askPlace makes
// the country and city required; the script does the same for a US state.
func profileForm(p config.Profile, errs map[string]string, askPlace bool) []formBlock {
	field := func(name, label, typ, value, placeholder, autocomplete string) formField {
		return formField{Name: name, Label: label, Type: typ, Value: value, Placeholder: placeholder, Autocomplete: autocomplete, Error: errs[name], HintClass: hintClass}
	}
	required := func(f formField) formField { f.Required = true; return f }
	list := func(name, label, placeholder string, items []string, hint string) formField {
		f := field(name, label, "", lines(items), placeholder, "")
		f.Rows, f.Hint, f.HintClass = 2, hint, hintSmall
		return f
	}

	current, _ := country.Code(p.Country)
	options := []selectOption{{"", "-", false}}
	for _, c := range country.All() {
		options = append(options, selectOption{c.Code, c.Name, c.Code == current})
	}
	countryField := field("country", "Country", "", "", "", "country")
	countryField.Options, countryField.Required = options, askPlace

	middle := field("middle_name", "Middle Name", "text", p.MiddleName, "Optional", "additional-name")
	middle.Hint = "Some brokers (especially background-check sites) match on full legal name"
	email := required(field("email", "Email Address", "email", p.Email, "jane@example.com", "email"))
	email.Hint = "This email will receive responses from data brokers, and identifies this profile in removal requests"
	city := field("city", "City", "text", p.City, "New York", "address-level2")
	city.Required = askPlace
	state := field("state", "State", "text", p.State, "NY", "address-level1")
	if askPlace {
		state.Attrs = `data-required-in="US"`
	}
	address := field("address", "Street Address", "text", p.Address, "123 Main St", "street-address")
	address.Span = "col-span-2"
	zip := field("zip_code", "ZIP", "text", p.ZipCode, "10001", "postal-code")
	zip.Attrs = `maxlength="10" pattern="[A-Za-z0-9][A-Za-z0-9 \-]{1,8}[A-Za-z0-9]" title="Letters, digits, spaces or hyphens (3 to 10 characters)"`
	phone := field("phone", "Phone", "tel", p.Phone, "+1 (555) 123-4567", "tel")
	phone.Attrs = `maxlength="30" pattern="[0-9+()\-. /]{6,30}" title="6 to 15 digits; spaces, + ( ) - . are fine"`
	dob := field("date_of_birth", "Date of Birth", "date", p.DateOfBirth, "", "bday")
	dob.Attrs = `min="1900-01-01"`
	nationalID := field("national_id", "Turkish ID or passport number", "text", p.NationalID, "", "off")
	nationalID.Hint = "Only the Turkish KVKK letter prints it. Leave it empty to send it only if the company asks."
	nationalID.Attrs = `maxlength="30"`
	nationality := field("nationality", "Nationality", "text", p.Nationality, "", "off")
	nationality.Hint = "Only the Turkish KVKK letter prints it. Leave it empty to send it only if the company asks."
	nationality.Attrs = `maxlength="60"`
	prev := list("previous_addresses", "Previous Addresses", "456 Old Street, San Francisco, CA", p.PreviousAddresses, "From roughly the last 5-7 years. A partial address still helps.")

	return []formBlock{
		{Rows: []formRow{
			{Class: "grid grid-cols-2 gap-4", Fields: []formField{
				required(field("first_name", "First Name", "text", p.FirstName, "Jane", "given-name")),
				required(field("last_name", "Last Name", "text", p.LastName, "Doe", "family-name")),
			}},
			{Fields: []formField{middle}},
			{Fields: []formField{email}},
		}},
		{Class: ruledBlock, Intro: []introLine{
			{Class: "font-medium text-primary mb-1", Text: "Where you live", English: true},
			{Class: "text-sm text-muted mb-4", Text: "Your country, and your state in the US, decide which privacy law your letters cite and which companies and pages you see. Your city helps a company tell you apart from others with your name.", English: true},
		}, BodyClass: "space-y-4", Rows: []formRow{
			{Class: "grid grid-cols-2 gap-4", Fields: []formField{countryField, state}},
			{Fields: []formField{city}},
		}},
		{Class: ruledBlock, Intro: []introLine{{Class: "text-sm text-muted mb-4", Text: "Optional: Helps brokers find your records"}}, BodyClass: "space-y-4", Rows: []formRow{
			{Class: "grid grid-cols-3 gap-3", Fields: []formField{address, zip}},
			{Class: "grid grid-cols-2 gap-4", Fields: []formField{phone, dob}},
		}},
		{Class: ruledBlock, Intro: []introLine{
			{Class: "text-sm text-muted mb-1", Text: "Optional: other names, addresses and contacts"},
			{Class: "text-xs text-muted mb-4", Text: "Brokers often hold records under an old address, a maiden name or a spelling without diacritics. One per line."},
		}, BodyClass: "space-y-4", Rows: []formRow{
			{Fields: []formField{list("name_variants", "Other Names", "Jane D.\nJane Smith", p.NameVariants, "")}},
			{Fields: []formField{list("additional_emails", "Other Email Addresses", "old.address@example.com", p.AdditionalEmails, "If you use a new address above, add your usual one here. Companies know you by it, but each one you write to will see it.")}},
			{Fields: []formField{list("additional_phones", "Other Phone Numbers", "+1 (555) 987-6543", p.AdditionalPhones, "")}},
			{Fields: []formField{prev}},
			{Fields: []formField{nationalID}},
			{Fields: []formField{nationality}},
		}},
	}
}

// profileFormFor is profileForm for a template, which may hand over a nil or
// missing Errors or AskPlace and a profile that is not yet set.
func profileFormFor(profile, errs, askPlace any) []formBlock {
	p, _ := profile.(config.Profile)
	e, _ := errs.(map[string]string)
	ask, _ := askPlace.(bool)
	return profileForm(p, e, ask)
}
