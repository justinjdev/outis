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
	"time"

	"github.com/justinjdev/outis/internal/config"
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

func linkWarning(text string) []string {
	if linkPattern.MatchString(text) {
		return []string{"It contains a link."}
	}
	return nil
}

// Warnings says what the person should notice before sending text.
func Warnings(cfg *config.Config, p config.Profile, text string) []string {
	out := linkWarning(text)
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
	return identifier(p, plain(text))
}

// What follows finds dates of birth, ID numbers and advertising IDs that the
// profile does not hold, or that are written in a less usual way. A label alone
// is fine ("I will not send my date of birth"), and so is a number without one,
// unless its shape gives it away.
const (
	monthName = `(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\b\.?`
	dayNumber = `\d{1,2}(?:st|nd|rd|th)?\b`
	anyDate   = `(?:\d{1,4} ?[/.\-] ?\d{1,2} ?[/.\-] ?\d{1,4}\b|\d{8}\b|\d{1,2} \d{1,2} (?:19|20)\d\d\b|(?:(?:19|20)\d\d )?` + monthName + `[\s\-]*` + dayNumber +
		`|` + dayNumber + `[\s\-]*(?:of )?` + monthName + `|` + monthName + `,?\s+(?:19|20)\d\d\b)`
	birthLabel = `\b(?:d\.?o\.?b\b\.?|date[ \-]of[ \-]birth\b|birth[ \-]?date\b|birthday\b)`

	// what may stand between a label and its value. Only a colon or "is" may be
	// followed by a new line.
	marks     = `[ \t*_"']*`
	bracketed = `(?: ?\([^)\n]{0,30}\))?`
	isWords   = `(?:(?:is|was|are|ends? (?:in|with)|ending(?: in| with)?|last (?:four|4)(?: digits)?|number|no\.?)[\s:]+)*`
	link      = marks + `(?:[:=#]\s*|[,\-]+ ?|\()?` + marks + isWords

	idWords = `(?: ?(?:card|number|num|no|nr|code|#)\b\.?)*`
	idValue = `(?:(?-i:[A-Z]{1,3})[ \-]|[a-z]{0,3})\d(?:[ .\-]?\d|[a-z]{1,2}\d){4,}`
)

func anyCase(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		out[i] = regexp.MustCompile(`(?im)` + p)
	}
	return out
}

var (
	labelledBirth = anyCase(
		birthLabel+bracketed+marks+`(?:[:=]\s*|[,\-]+ ?)?`+marks+`(?:(?:which |that )?(?:is|was)\s+(?:on )?)?(?:the )?(?:`+anyDate+`|(?:19|20)\d\d\b)`,
		birthLabel+` ?\( ?`+anyDate+` ?\)`,
		anyDate+`,? ?(?:\( ?(?:my )?`+birthLabel+` ?\)|(?:is|was) my `+birthLabel+`)`,
		`\bborn\b(?: ?[:,\-] ?| )(?:(?:in|at) [^.\n\d]{1,40} )?(?:(?:on|in)\s+)?(?:the )?`+anyDate,
	)
	labelledID = anyCase(
		`\b(?:ssn|social security|social insurance|itin|(?-i:TIN|SIN))\b`+idWords+bracketed+link+`(?:[x*#]{2,3}[ \-]*){0,2}\d(?:[ .\-]?\d){3,}`,
		`\b(?:passport|driver'?s?'? licen[cs]e|driving licen[cs]e|national insurance|national id(?:entity|entification)?|(?:government|state)(?:[ \-]issued)? id|`+
			`tax(?:payer)? id(?:entification)?|(?:id|identity) card|kimlik|aadhaar|(?-i:NINO|CPF|DNI|NIE|NIF|BSN|PESEL|CURP))\b`+idWords+bracketed+link+idValue,
		`(?:\bmy |^\W*)(?:own |personal )?(?:id|identity|identification) (?:card )?(?:number|no\b\.?)`+bracketed+link+idValue,
	)
	labelledAdID = anyCase(`\b(?:advertising id(?:entifier)?|ad id|idfa|idfv|aaid|gaid|maid)\b`+idWords+bracketed+link+`[0-9a-f](?:-?[0-9a-f]){11,}\b`,
		`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	ssnShape = regexp.MustCompile(`\d{3}([\-. ])\d{2}([\-. ])\d{4}`)
)

func identifier(p config.Profile, text string) string {
	matches := func(list []*regexp.Regexp) bool {
		return slices.ContainsFunc(list, func(re *regexp.Regexp) bool { return re.MatchString(text) })
	}
	holds := func(patterns []*regexp.Regexp) bool { return len(detail{patterns: patterns}.in(text)) > 0 }
	switch {
	case matches(labelledBirth) || holds(birthSpellings(p.DateOfBirth)):
		return "It seems to contain a date of birth. Outis never sends one."
	case matches(labelledID) || holds(characters(p.NationalID)) || hasSSN(p, text):
		return "It seems to contain an ID number, such as a Social Security or passport number. Outis never sends one."
	case matches(labelledAdID) || slices.ContainsFunc(p.AdvertisingIDs, func(a config.AdvertisingID) bool { return holds(characters(a.ID)) }):
		return "It seems to contain an advertising ID. Outis never sends one in a reply like this."
	}
	return ""
}

// birthSpellings finds a saved date of birth, which the profile keeps as
// YYYY-MM-DD, in the ways that birthPatterns leaves out.
func birthSpellings(date string) []*regexp.Regexp {
	at, err := time.Parse(time.DateOnly, strings.TrimSpace(date))
	if err != nil {
		return nil
	}
	y, m, d := fmt.Sprint(at.Year()), fmt.Sprintf("0?%d", int(at.Month())), fmt.Sprintf("0?%d", at.Day())
	month := at.Month().String()
	name, day := `(?:`+month+`|`+month[:3]+`t?)`, d+`(?:st|nd|rd|th)?`
	const sep, gap = `\s*[/.,\- ]\s*`, `[\s.,\-]*`
	return anyCase(y+sep+m+sep+d, m+sep+d+sep+y, d+sep+m+sep+y, at.Format("20060102"), at.Format("01022006"), at.Format("02012006"),
		name+gap+day+gap+`(?:of )?`+y, day+gap+`(?:of )?`+name+gap+y, y+gap+name+gap+day)
}

// hasSSN reports whether text has a number grouped like a Social Security
// number that is neither part of a longer one nor of the person's own phone.
func hasSSN(p config.Profile, text string) bool {
	var phones [][]int
	for _, n := range append([]string{p.Phone}, p.AdditionalPhones...) {
		phones = append(phones, detail{patterns: anyPhone(n)}.in(text)...)
	}
	digitAt := func(i int) bool { return i >= 0 && i < len(text) && text[i] >= '0' && text[i] <= '9' }
	for _, m := range ssnShape.FindAllStringSubmatchIndex(text, -1) {
		start, end, sep := m[0], m[1], text[m[2]]
		longer := start > 0 && text[start-1] == sep && digitAt(start-2) || end < len(text) && text[end] == sep && digitAt(end+1)
		inPhone := slices.ContainsFunc(phones, func(f []int) bool { return f[0] <= start && end <= f[1] })
		if sep == text[m[4]] && bounded(text, start, end) && !longer && !inPhone {
			return true
		}
	}
	return false
}
