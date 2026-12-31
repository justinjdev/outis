// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/drumandbytes/delistd/internal/config"
)

// The letters Outis may send by itself, once the person approved the wording.
const (
	LetterDetails = "details"
	LetterAppeal  = "appeal"
	LetterOverdue = "overdue"
)

// Letter is one of them, as Settings describes it.
type Letter struct{ ID, Title, When string }

// Letters is every fixed letter, in the order Settings shows them.
var Letters = []Letter{
	{LetterDetails, "When a company can’t find you", "It gives only the details the company asks for, and only the ones you allow below."},
	{LetterAppeal, "When a company refuses without a legal reason", "If it does name a law or an exemption, the reply comes to you instead."},
	{LetterOverdue, "When a company answered but missed the deadline", "It goes out 50 days after your request, or 95 if the company asked for the one extension the law allows."},
}

// The Texas sections were read on statutes.capitol.texas.gov on 2026-12-31.
var wordings = map[string]string{
	LetterDetails: `Hello,

Thank you for your reply. Here are the details you asked for, only so you can find my records:

{{details}}
Please go ahead with my request of {{date}} and confirm by email once it is done.

Thank you,
{{name}}
`,
	LetterAppeal: `Hello,

I am appealing your decision not to act on my request of {{date}}, under section 541.053 of the Texas Business and Commerce Code. Please review it and send me your decision in writing, with your reasons, within 60 days of receiving this. If you deny this appeal, please tell me how to submit a complaint to the Texas Attorney General.

Thank you,
{{name}}
`,
	LetterOverdue: `Hello,

I sent you a request on {{date}} under chapter 541 of the Texas Business and Commerce Code. Section 541.052 requires an answer within 45 days of receiving it, and I have no final answer from you. Please complete it, or tell me in writing why you won't and how I can appeal.

Thank you,
{{name}}
`,
}

// Digest identifies a letter's wording, so an approval holds only for the text
// the person read.
func Digest(id string) string {
	sum := sha256.Sum256([]byte(id + "\n" + wordings[id]))
	return hex.EncodeToString(sum[:])
}

// Approved reports whether the person approved the letter as it is now.
func Approved(cfg *config.Config, id string) bool {
	_, known := wordings[id]
	return known && slices.Contains(cfg.AIReplies.Letters, Digest(id))
}

func fillLetter(id string, p config.Profile, date, list string) string {
	return strings.NewReplacer("{{date}}", date, "{{details}}", list, "{{name}}", strings.TrimSpace(p.FirstName+" "+p.LastName)).Replace(wordings[id])
}

// Preview is a letter as p sends it, with the parts that differ named.
func Preview(id string, p config.NamedProfile) string {
	return fillLetter(id, p.Profile, "[the date of your request]", "[the details it asks for, from the ones you allow]\n")
}

func letterText(id string, p config.Profile, date string, asked []string) string {
	var list strings.Builder
	for _, k := range detailKinds {
		if slices.Contains(asked, k.id) {
			fmt.Fprintf(&list, "- %s: %s\n", k.title, strings.Join(k.values(p), ", "))
		}
	}
	return fillLetter(id, p, date, list.String())
}

type detailKind struct {
	id, title, choice string // choice is the label in Settings; "" for what every letter carries
	values            func(config.Profile) []string
}

func present(values ...string) []string {
	return slices.DeleteFunc(values, func(v string) bool { return strings.TrimSpace(v) == "" })
}

var detailKinds = []detailKind{
	{kindName, "Name", "", func(p config.Profile) []string { return present(strings.TrimSpace(p.FullName())) }},
	{kindEmail, "Email", "", func(p config.Profile) []string { return present(p.Email) }},
	{kindEmails, "Other emails", "your other emails", func(p config.Profile) []string { return present(slices.Clone(p.AdditionalEmails)...) }},
	{kindPhone, "Phone", "your phone numbers", func(p config.Profile) []string { return present(append([]string{p.Phone}, p.AdditionalPhones...)...) }},
	{kindAddress, "Street address", "your street address", func(p config.Profile) []string { return present(p.Address) }},
	{kindCity, "City", "", func(p config.Profile) []string { return present(p.City) }},
	{kindState, "State", "", func(p config.Profile) []string { return present(p.State) }},
	{kindZIP, "ZIP code", "", func(p config.Profile) []string { return present(p.ZipCode) }},
	{kindPrevious, "Previous addresses", "your previous addresses", func(p config.Profile) []string { return present(slices.Clone(p.PreviousAddresses)...) }},
}

// Choice is a detail the person may allow in Settings.
type Choice struct{ ID, Label string }

// Choices are the details no letter carries unless the person allows it.
func Choices() []Choice {
	var out []Choice
	for _, k := range detailKinds {
		if k.choice != "" {
			out = append(out, Choice{k.id, strings.ToUpper(k.choice[:1]) + k.choice[1:]})
		}
	}
	return out
}

func allowed(cfg *config.Config, kind string) bool {
	i := slices.IndexFunc(detailKinds, func(k detailKind) bool { return k.id == kind })
	return i >= 0 && (detailKinds[i].choice == "" || slices.Contains(cfg.AIReplies.Allow, kind))
}

func allowedKinds(cfg *config.Config) []string {
	var out []string
	for _, k := range detailKinds {
		if allowed(cfg, k.id) {
			out = append(out, k.id)
		}
	}
	return out
}

// Warnings says what the person should notice before sending text.
func Warnings(cfg *config.Config, p config.Profile, text string) []string {
	var out []string
	if linkPattern.MatchString(text) {
		out = append(out, "It contains a link.")
	}
	known := details(p)
	for _, k := range detailKinds {
		if !allowed(cfg, k.id) && slices.ContainsFunc(known, func(d detail) bool { return d.kind == k.id && len(d.in(text)) > 0 }) {
			out = append(out, "It gives out "+k.choice+", which you have not allowed.")
		}
	}
	return out
}

var blank = regexp.MustCompile(`\[[A-Z][A-Z ]+(?: [0-9]+)?\]`)

// Blocked says why text can't be sent at all, or "".
func Blocked(p config.Profile, text string) string {
	if strings.TrimSpace(text) == "" {
		return "There is nothing to send."
	}
	if m := blank.FindString(text); m != "" {
		return "It still has a blank to fill in: " + m
	}
	for _, d := range details(p) {
		if neverSent(d.kind) && len(d.in(text)) > 0 {
			return "It contains your date of birth or an ID number. Outis never sends those."
		}
	}
	return ""
}
