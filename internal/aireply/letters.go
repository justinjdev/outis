// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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

// notices is what to look at in any text, whoever wrote it. theirs is the
// company's own email: a code from there is one it already has.
func notices(text, theirs string) []string {
	var out []string
	if linkPattern.MatchString(text) {
		out = append(out, "It contains a link.")
	}
	theirs = strings.ToLower(plain(theirs))
	for _, code := range longCode.FindAllString(plain(text), -1) {
		if !strings.Contains(theirs, strings.ToLower(code)) {
			return append(out, "It contains a long code. Check that it is not your device's advertising ID.")
		}
	}
	return out
}

// Warnings says what the person should notice before sending text.
func Warnings(cfg *config.Config, p config.Profile, text string) []string {
	return warnings(cfg, p, text, "")
}

func warnings(cfg *config.Config, p config.Profile, text, theirs string) []string {
	out := notices(text, theirs)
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
	if what := hiddenIn(text); what != "" {
		return "It contains a character that can't be seen (" + what + "). Outis sends only what you can read, so take it out."
	}
	text = plain(text)
	if m := blank.FindString(text); m != "" {
		return "It still has a blank to fill in: " + m
	}
	for _, d := range details(p) {
		if neverSent(d.kind) && len(d.in(text)) > 0 {
			return "It contains your date of birth or an ID number. Outis never sends those."
		}
	}
	return identifier(p, text)
}

// What follows finds dates of birth, ID numbers and advertising IDs that the
// profile does not hold, or that are written in a less usual way. A label alone
// is fine ("I will not send my date of birth"), and so is a number without one,
// unless its shape gives it away.
const (
	monthName = `(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)`
	dayNumber = `\d{1,2}(?:st|nd|rd|th)?`
	dateGap   = `[\s\-/.,]*`
	fullYear  = `(?:19|20)\d\d\b`
	anyDate   = `(?:\d{1,4} ?[/.\-] ?\d{1,2} ?[/.\-] ?\d{1,4}\b|\d{8}\b|\d{1,2} \d{1,2} ` + fullYear + `|\d{1,2} ?[/.\-] ?` + fullYear +
		`|(?:(?:19|20)\d\d )?` + monthName + dateGap + `(?:the )?` + dayNumber + `\b|` + monthName + dateGap + fullYear +
		`|` + dayNumber + dateGap + `(?:of )?` + monthName + `(?:\b|\d)(?:` + dateGap + `'?\d{2,4}\b)?)`

	// what may stand between a label and its value
	marks     = `[\s*_"'|]*`
	lineMarks = `[ \t*_"'|]*`
	aside     = `(?:,[^,.;\n\d]{1,40},\s*(?:is|was)\b\s*)?`
	theDay    = `(?:(?:mon|tues|wednes|thurs|fri|satur|sun)day,?\s+)?(?:the )?`
	bracketed = `(?: ?\([^)\n]{0,30}\))?`
	pointing  = `(?:[.,;!]?\s*(?:(?:it|that|this|which|here|mine)\s+(?:is|was)|it's|is|was|are|ends? (?:in|with)|ending(?: in| with)?|last (?:four|4)(?: digits)?)\b(?:\s+on\b)?[\s:]*)*`
	joined    = `(?P<link>` + aside + marks + `(?:[:=#]|[,\-]+|\()?` + marks + pointing + `)`

	birthLabel = `\b(?:d\.?o\.?b\.?|date[ \-]of[ \-]birth|birth[ \-]?date|birthday)`
	ssnLabel   = `\b(?:ssn|social security|social insurance|itin|(?-i:TIN|SIN))`
	idLabel    = `\b(?:passport|driver'?s?'? licen[cs]e|driving licen[cs]e|national insurance|national id(?:entity|entification)?|(?:government|state)(?:[ \-]issued)? id|` +
		`tax(?:payer)? id(?:entification)?|(?:id|identity) card|kimlik|aadhaar|(?-i:NINO|CPF|DNI|NIE|NIF|BSN|PESEL|CURP))`
	ownIDLabel = `(?:\bmy |^\W*)(?:own |personal )?(?:id|identity|identification) (?:card )?(?:number|no\b\.?)`
	adIDLabel  = `\b(?:advertising id(?:entifier)?|ad id|idfa|idfv|aaid|gaid|maid)`

	idWords = `(?: ?(?:(?:card|number|num|no|nr|code)\.?|#))*`
	idValue = `(?P<value>(?:(?-i:[A-Z]{1,3})[ \-]|[a-z]{0,3})\d(?:[ .\-]?\d|[a-z]{1,2}\d){4,})`
	idGap   = `(?:\s{0,3}[.\-/]\s{0,3}|\s{1,3})`
	nine    = `(?:\d{9}|\d{3}` + idGap + `\d{2}` + idGap + `\d{4}|\d{3}` + idGap + `\d{3}` + idGap + `\d{3}|\d{5}` + idGap + `\d{4})\b`
	masks   = `(?:[x*#]{2,3}[ \-]*){0,2}`
)

// labelled is a label with its value. Where only a dash, a comma, a bracket or
// a new line joins them, the value may belong to the next thought, and stray
// says when it does.
type labelled struct {
	re    *regexp.Regexp
	stray func(before, value, after string) bool
}

func label(pattern string, stray func(before, value, after string) bool) labelled {
	return labelled{regexp.MustCompile(`(?im)` + pattern), stray}
}

func (l labelled) in(text string) bool {
	link, value := l.re.SubexpIndex("link"), l.re.SubexpIndex("value")
	for _, m := range l.re.FindAllStringSubmatchIndex(text, -1) {
		if l.stray == nil {
			return true
		}
		joint := text[m[2*link]:m[2*link+1]]
		loosely := strings.ContainsAny(joint, ",-(\n") && !strings.ContainsAny(joint, ":=") && !strings.ContainsFunc(joint, unicode.IsLetter)
		found, after := text[m[2*value]:m[2*value+1]], text[m[1]:]
		if !section.MatchString(found+after) && (!loosely || !l.stray(text[:m[0]], found, after)) {
			return true
		}
	}
	return false
}

var (
	refusing    = regexp.MustCompile(`(?i)\b(?:no|not|never|without|cannot|refuse|decline|\w+n't)\b`)
	sentenceEnd = regexp.MustCompile(`[.!?]\s|\n\s*\n`)
	yearIn      = regexp.MustCompile(`(?:19|20)\d\d`)
	section     = regexp.MustCompile(`^\d{3,4}\.\d{2,4}(?:$|[^\d.\-/]|[.\-/](?:$|\D))`) // of a law, such as 541.052
	followed    = regexp.MustCompile(`^[.\-/]\d`)
)

// refused reports whether the sentence that before ends in says no.
func refused(before string) bool {
	if ends := sentenceEnd.FindAllStringIndex(before, -1); ends != nil {
		before = before[ends[len(ends)-1][1]:]
	}
	return refusing.MatchString(before)
}

// recent reports whether a date is of the last few years, as a request's is
// and a birth date hardly.
func recent(date string) (is, known bool) {
	y, err := strconv.Atoi(yearIn.FindString(date))
	return err == nil && y >= time.Now().Year()-5, err == nil
}

func strayDate(before, value, _ string) bool {
	is, known := recent(value)
	return is || !known && refused(before)
}

func strayNumber(before, value, after string) bool {
	is, _ := recent(value)
	return followed.MatchString(after) || is && (len(value) == 4 || strings.Count(value, "-") == 2) ||
		refused(before) && !strings.ContainsFunc(value, unicode.IsLetter)
}

var (
	labelledBirth = []labelled{
		label(birthLabel+bracketed+`(?P<link>`+aside+lineMarks+`(?:[:=]\s*|[,\-]+ ?|\( ?)?`+lineMarks+pointing+`)`+theDay+`(?P<value>`+anyDate+`|`+fullYear+`)`, strayDate),
		label(`^[ \t*_\-"']*(?:my )?`+birthLabel+`(?P<link>`+lineMarks+`\n\s*)`+theDay+`(?P<value>`+anyDate+`)`, strayDate),
		label(`(?P<value>`+anyDate+`),?(?P<link> ?\( ?| (?:is|was) )(?:my )?`+birthLabel, strayDate),
		label(`\bborn\b(?: ?[:,\-] ?| )(?:(?:in|at) [^.\n\d]{1,40} )?(?:(?:on|in)\s+)?`+theDay+anyDate, nil),
	}
	labelledID = []labelled{
		label(ssnLabel+idWords+bracketed+joined+masks+nine, nil),
		label(ssnLabel+idWords+bracketed+joined+masks+`(?P<value>\d{4}(?:[ \-]?\d)*)\b`, strayNumber),
		label(idLabel+idWords+bracketed+joined+idValue, strayNumber),
		label(ownIDLabel+bracketed+joined+idValue, strayNumber),
	}
	labelledAdID = []labelled{label(adIDLabel+idWords+bracketed+joined+`[0-9a-f](?:-?[0-9a-f]){11,}\b`, nil)}

	longCode  = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	ssnShape  = regexp.MustCompile(`\d{3}( ?[\-./] ?| )\d{2}( ?[\-./] ?| )\d{4}`)
	phoneWord = regexp.MustCompile(`(?i)\b(?:call|phone|tel|telephone|fax|dial|text|mobile|cell|reach|ring)\b[^.\n\d]{0,20}$`)
	tollFree  = regexp.MustCompile(`^8(?:00|33|44|55|66|77|88)`)
)

func identifier(p config.Profile, text string) string {
	has := func(list []labelled) bool {
		return slices.ContainsFunc(list, func(l labelled) bool { return l.in(text) })
	}
	switch {
	case has(labelledBirth) || standsIn(text, birthSpellings(p.DateOfBirth)):
		return "It seems to contain a date of birth. Outis never sends one."
	case has(labelledID) || standsIn(text, characters(p.NationalID)) || hasSSN(p, text):
		return "It seems to contain an ID number, such as a Social Security or passport number. Outis never sends one."
	case has(labelledAdID) || slices.ContainsFunc(p.AdvertisingIDs, func(a config.AdvertisingID) bool { return standsIn(text, characters(a.ID)) }):
		return "It seems to contain an advertising ID. Outis never sends one in a reply like this."
	}
	return ""
}

// standsIn finds a saved value also where it is glued to a word, but not
// inside a longer number or word.
func standsIn(text string, patterns []*regexp.Regexp) bool {
	same := func(a, b rune) bool {
		return unicode.IsDigit(a) && unicode.IsDigit(b) || unicode.IsLetter(a) && unicode.IsLetter(b)
	}
	for _, re := range patterns {
		for _, m := range re.FindAllStringIndex(text, -1) {
			first, _ := utf8.DecodeRuneInString(text[m[0]:])
			last, _ := utf8.DecodeLastRuneInString(text[:m[1]])
			before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
			after, _ := utf8.DecodeRuneInString(text[m[1]:])
			if !same(before, first) && !same(last, after) {
				return true
			}
		}
	}
	return false
}

// birthSpellings finds a saved date of birth, which the profile keeps as
// YYYY-MM-DD, in the ways that birthPatterns leaves out. The month and the year
// alone count too.
func birthSpellings(date string) []*regexp.Regexp {
	at, err := time.Parse(time.DateOnly, strings.TrimSpace(date))
	if err != nil {
		return nil
	}
	y, m, d := fmt.Sprint(at.Year()), fmt.Sprintf("0?%d", int(at.Month())), fmt.Sprintf("0?%d", at.Day())
	month := at.Month().String()
	name, day, year := `(?:`+month+`|`+month[:3]+`t?)`, d+`(?:st|nd|rd|th)?`, fmt.Sprintf(`(?:%s|%02d)`, y, at.Year()%100)
	const sep, gap = `\s*[/.,\-| ]\s*`, `[\s.,\-/']*`
	var out []*regexp.Regexp
	for _, form := range []string{y + sep + m + sep + d, m + sep + d + sep + y, d + sep + m + sep + y, at.Format("20060102"), at.Format("01022006"), at.Format("02012006"),
		name + gap + `(?:the )?` + day + gap + `(?:of )?` + year, day + gap + `(?:of )?` + name + gap + year, y + gap + name + gap + day, name + gap + `(?:of )?` + y, m + ` ?[/.\-] ?` + y} {
		out = append(out, regexp.MustCompile(`(?i)`+form))
	}
	return out
}

// hasSSN reports whether text has a number grouped like a Social Security
// number that is neither part of a longer one nor a phone number.
func hasSSN(p config.Profile, text string) bool {
	var phones [][]int
	for _, n := range append([]string{p.Phone}, p.AdditionalPhones...) {
		phones = append(phones, detail{patterns: anyPhone(n)}.in(text)...)
	}
	digitAt := func(i int) bool { return i >= 0 && i < len(text) && text[i] >= '0' && text[i] <= '9' }
	for _, m := range ssnShape.FindAllStringSubmatchIndex(text, -1) {
		start, end, gap := m[0], m[1], text[m[2]:m[3]]
		sep := (strings.TrimSpace(gap) + " ")[0]
		longer := start > 0 && text[start-1] == sep && digitAt(start-2) || end < len(text) && text[end] == sep && digitAt(end+1)
		phone := slices.ContainsFunc(phones, func(f []int) bool { return f[0] <= start && end <= f[1] }) ||
			phoneWord.MatchString(text[:start]) && (sep != '-' || tollFree.MatchString(text[start:]))
		if gap == text[m[4]:m[5]] && bounded(text, start, end) && !longer && !phone {
			return true
		}
	}
	return false
}
