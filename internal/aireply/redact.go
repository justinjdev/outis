// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package aireply lets Claude read what companies answer, and acts on it
// within rules that are code, not instructions to the model. Claude sees the
// text with the person's details hidden and returns one decision. It has no
// tools; Outis checks the decision and does the sending.
package aireply

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/inbox"
)

// maxText is the most of a reply, in characters, that is sent. Answers are
// short; what follows is footers and threads.
const maxText = 20000

// Kinds of details, as Claude names them and Settings stores them.
const (
	kindName      = "name"
	kindEmail     = "email"
	kindEmails    = "other_emails"
	kindPhone     = "phone"
	kindAddress   = "street_address"
	kindPrevious  = "previous_addresses"
	kindCity      = "city"
	kindState     = "state"
	kindZIP       = "zip"
	kindBirth     = "date_of_birth"
	kindID        = "government_id"
	kindAdID      = "advertising_id"
	kindOtherInfo = "other"
)

// detail is one fact about the person: the label Claude sees, the value the
// label stands for, and how it may be written.
type detail struct {
	label, kind, value string
	patterns           []*regexp.Regexp
}

// neverSent are labels Fill leaves alone, whatever a draft says.
func neverSent(kind string) bool { return kind == kindBirth || kind == kindID || kind == kindAdID }

// nameWords are first and last names that are also words of ordinary English
// letters. They are hidden only when written with a capital.
var nameWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`will mark may grant grace hope faith joy rose art bill chase drew frank guy jack pat rich rob sue dean page
		young long short black white brown green gray king price best day case law park banks rice church wood stone hill field fields lane street
		house west north east south bush cook baker carter mason miller parker porter potter walker ward wise good love small strong sharp power powers
		major june april august summer dawn eve iris ivy lily olive pearl ruby sage sky star sunny violet winter bishop knight marshall page pope reed
		ray ross rush sterling stock story swift temple waters weeks wells woods an do so an to in on see can`) {
		nameWords[w] = true
	}
}

func fold(s string) string {
	out, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), s)
	if err != nil {
		return s
	}
	return out
}

// spellings compiles the ways parts, in order, may be written with sep between
// them, with and without accents.
func spellings(sep string, parts ...string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, f := range []func(string) string{func(s string) string { return s }, fold} {
		var words []string
		for _, p := range parts {
			for _, w := range strings.Fields(p) {
				words = append(words, regexp.QuoteMeta(f(w)))
			}
		}
		if len(words) > 0 {
			out = append(out, regexp.MustCompile(`(?i)`+strings.Join(words, sep)))
		}
	}
	return out
}

func wordPattern(name string) []*regexp.Regexp {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) < 2 {
		return nil
	}
	if !nameWords[strings.ToLower(name)] {
		return spellings(`\s+`, name)
	}
	first, size := utf8.DecodeRuneInString(name)
	title := string(unicode.ToUpper(first)) + strings.ToLower(name[size:])
	return []*regexp.Regexp{regexp.MustCompile(regexp.QuoteMeta(title) + "|" + regexp.QuoteMeta(strings.ToUpper(name)))}
}

func fullNamePatterns(p config.Profile) []*regexp.Regexp {
	first, middle, last := strings.TrimSpace(p.FirstName), strings.TrimSpace(p.MiddleName), strings.TrimSpace(p.LastName)
	if first == "" || last == "" {
		return nil
	}
	out := append(spellings(`\s+`, first, last), spellings(`,?\s+`, last, first)...)
	if middle != "" {
		out = append(out, spellings(`\s+`, first, middle, last)...)
		out = append(out, spellings(`,?\s+`, last, first, middle)...)
	}
	// a middle initial the person may not have given
	initial := regexp.QuoteMeta(first) + `\s+\p{L}\.?\s+` + regexp.QuoteMeta(last)
	return append(out, regexp.MustCompile(`(?i)`+initial), regexp.MustCompile(`(?i)`+fold(initial)))
}

func emailPatterns(addr string) []*regexp.Regexp {
	local, domain, ok := strings.Cut(strings.TrimSpace(addr), "@")
	if !ok || local == "" {
		return nil
	}
	return []*regexp.Regexp{regexp.MustCompile(`(?i)` + regexp.QuoteMeta(local) + `(?:@|%40)` + regexp.QuoteMeta(domain))}
}

func phonePatterns(number string) []*regexp.Regexp {
	var digits []string
	for _, r := range number {
		if r >= '0' && r <= '9' {
			digits = append(digits, string(r))
		}
	}
	if len(digits) == 11 && digits[0] == "1" {
		digits = digits[1:]
	}
	if len(digits) < 7 {
		return nil
	}
	prefix := `(?:\+?1[\s.\-]*)?\(?`
	if len(digits) != 10 {
		prefix = `\+?`
	}
	return []*regexp.Regexp{regexp.MustCompile(prefix + strings.Join(digits, `[\s().\-]*`))}
}

// streetWords are the usual words after a street's name and how they are cut.
var streetWords = [][]string{
	{"street", "st"}, {"avenue", "ave", "av"}, {"road", "rd"}, {"drive", "dr"}, {"lane", "ln"}, {"boulevard", "blvd"}, {"court", "ct"}, {"circle", "cir"},
	{"place", "pl"}, {"parkway", "pkwy"}, {"highway", "hwy"}, {"trail", "trl"}, {"terrace", "ter"}, {"square", "sq"}, {"way"}, {"loop"}, {"cove", "cv"},
	{"apartment", "apt", "unit"}, {"suite", "ste"}, {"north", "n"}, {"south", "s"}, {"east", "e"}, {"west", "w"},
}

const lastStreetType = 17 // streetWords before this index end a street's name

func addressPatterns(address string) []*regexp.Regexp {
	words := strings.FieldsFunc(address, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",.#", r) })
	if len(words) < 2 {
		return nil
	}
	parts, core := make([]string, len(words)), 0
	for i, w := range words {
		parts[i] = regexp.QuoteMeta(w)
		for n, forms := range streetWords {
			if slices.Contains(forms, strings.ToLower(w)) {
				parts[i] = `(?:` + strings.Join(forms, "|") + `)`
				if core == 0 && i >= 2 && n < lastStreetType {
					core = i + 1
				}
			}
		}
	}
	const sep = `[\s,.#]+`
	out := []*regexp.Regexp{regexp.MustCompile(`(?i)` + strings.Join(parts, sep))}
	if core > 0 && core < len(parts) { // the street alone
		out = append(out, regexp.MustCompile(`(?i)`+strings.Join(parts[:core], sep)))
	}
	return out
}

func birthPatterns(date string) []*regexp.Regexp {
	date = strings.TrimSpace(date)
	if date == "" {
		return nil
	}
	forms := []string{regexp.QuoteMeta(date)}
	for _, layout := range []string{"2006-01-02", "01/02/2006", "1/2/2006", "January 2, 2006", "Jan 2, 2006", "2 January 2006", "02.01.2006", "2.1.2006"} {
		at, err := time.Parse(layout, date)
		if err != nil {
			continue
		}
		d, m := fmt.Sprintf("0?%d", at.Day()), fmt.Sprintf("0?%d", int(at.Month()))
		year := fmt.Sprintf("(?:%d|%02d)", at.Year(), at.Year()%100)
		month := at.Month().String()
		name := "(?:" + month + "|" + month[:3] + `\.?)`
		const sep = `[/.\- ]`
		forms = append(forms, fmt.Sprint(at.Year())+sep+m+sep+d, m+sep+d+sep+year, d+sep+m+sep+year,
			name+`\s+`+d+`(?:st|nd|rd|th)?,?\s+`+year, d+`(?:st|nd|rd|th)?\s+`+name+`,?\s+`+year)
		break
	}
	return []*regexp.Regexp{regexp.MustCompile(`(?i)` + strings.Join(forms, "|"))}
}

// details lists what is known about p, in the order in which overlapping
// matches win.
func details(p config.Profile) []detail {
	var out []detail
	add := func(label, kind, value string, patterns []*regexp.Regexp) {
		if value = strings.TrimSpace(value); value != "" && len(patterns) > 0 {
			out = append(out, detail{label, kind, value, patterns})
		}
	}
	add("[EMAIL]", kindEmail, p.Email, emailPatterns(p.Email))
	for i, e := range p.AdditionalEmails {
		add(fmt.Sprintf("[OTHER EMAIL %d]", i+1), kindEmails, e, emailPatterns(e))
	}
	for i, a := range p.PreviousAddresses {
		add(fmt.Sprintf("[PREVIOUS ADDRESS %d]", i+1), kindPrevious, a, addressPatterns(a))
	}
	add("[ADDRESS]", kindAddress, p.Address, addressPatterns(p.Address))
	add("[PHONE]", kindPhone, p.Phone, phonePatterns(p.Phone))
	for i, n := range p.AdditionalPhones {
		add(fmt.Sprintf("[OTHER PHONE %d]", i+1), kindPhone, n, phonePatterns(n))
	}
	add("[DATE OF BIRTH]", kindBirth, p.DateOfBirth, birthPatterns(p.DateOfBirth))
	if len(strings.TrimSpace(p.NationalID)) > 3 {
		add("[ID NUMBER]", kindID, p.NationalID, spellings(`\s+`, p.NationalID))
	}
	for _, a := range p.AdvertisingIDs {
		add("[ADVERTISING ID]", kindAdID, a.ID, spellings(`\s+`, a.ID))
	}
	add("[NAME]", kindName, strings.TrimSpace(p.FullName()), fullNamePatterns(p))
	for i, n := range p.NameVariants {
		if strings.Contains(strings.TrimSpace(n), " ") {
			add(fmt.Sprintf("[OTHER NAME %d]", i+1), kindName, n, spellings(`\s+`, n))
		} else {
			add(fmt.Sprintf("[OTHER NAME %d]", i+1), kindName, n, wordPattern(n))
		}
	}
	add("[FIRST NAME]", kindName, p.FirstName, wordPattern(p.FirstName))
	add("[LAST NAME]", kindName, p.LastName, wordPattern(p.LastName))
	add("[CITY]", kindCity, p.City, wordPattern(p.City))
	if zip := strings.TrimSpace(p.ZipCode); len(zip) >= 4 {
		add("[ZIP]", kindZIP, zip, []*regexp.Regexp{regexp.MustCompile(`(?i)` + regexp.QuoteMeta(zip) + `(?:-\d{4})?`)})
	}
	return out
}

var linkPattern = regexp.MustCompile(`(?i)https?://[^\s<>"'\])]+|www\.[^\s<>"'\])]+|\b(?:[a-z0-9-]+\.)+[a-z]{2,}/[^\s<>"'\])]+`)

type span struct {
	start, end, order int
	text              string
}

// bounded reports whether a match is not part of a longer word or number.
func bounded(text string, start, end int) bool {
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	first, _ := utf8.DecodeRuneInString(text[start:])
	last, _ := utf8.DecodeLastRuneInString(text[:end])
	before, _ := utf8.DecodeLastRuneInString(text[:start])
	after, _ := utf8.DecodeRuneInString(text[end:])
	return (!inWord(first) || !inWord(before)) && (!inWord(last) || !inWord(after))
}

func (d detail) in(text string) [][]int {
	var out [][]int
	for _, re := range d.patterns {
		for _, m := range re.FindAllStringIndex(text, -1) {
			if bounded(text, m[0], m[1]) {
				out = append(out, m)
			}
		}
	}
	return out
}

// Hide replaces p's details with labels such as [NAME], and links with
// [LINK host], since a link can carry an address or a personal code.
func Hide(p config.Profile, text string) string {
	var spans []span
	for _, m := range linkPattern.FindAllStringIndex(text, -1) {
		link := strings.TrimRight(text[m[0]:m[1]], ".,;:!?")
		host := link
		if _, rest, ok := strings.Cut(link, "://"); ok {
			host = rest
		}
		if i := strings.IndexAny(host, "/?#"); i >= 0 {
			host = host[:i]
		}
		spans = append(spans, span{m[0], m[0] + len(link), 0, "[LINK " + host + "]"})
	}
	for i, d := range details(p) {
		for _, m := range d.in(text) {
			spans = append(spans, span{m[0], m[1], i + 1, d.label})
		}
	}
	slices.SortStableFunc(spans, func(a, b span) int {
		return cmp.Or(cmp.Compare(a.order, b.order), cmp.Compare(b.end-b.start, a.end-a.start))
	})
	var keep []span
	for _, s := range spans {
		if !slices.ContainsFunc(keep, func(k span) bool { return s.start < k.end && k.start < s.end }) {
			keep = append(keep, s)
		}
	}
	slices.SortFunc(keep, func(a, b span) int { return cmp.Compare(a.start, b.start) })
	var b strings.Builder
	at := 0
	for _, s := range keep {
		b.WriteString(text[at:s.start] + s.text)
		at = s.end
	}
	return b.String() + text[at:]
}

// Fill puts p's details back where a draft has their labels. A date of birth
// or an ID number is never filled in.
func Fill(p config.Profile, text string) string {
	for _, d := range details(p) {
		if !neverSent(d.kind) {
			text = strings.ReplaceAll(text, d.label, d.value)
		}
	}
	return text
}

// Clean is what the company itself wrote, as plain text: no markup and no copy
// of the person's letter.
func Clean(body string) string {
	text := []rune(inbox.OwnText(body))
	if len(text) > maxText {
		return string(text[:maxText]) + " [cut here]"
	}
	return string(text)
}

var plainQuotes = strings.NewReplacer("’", "'", "‘", "'", "“", `"`, "”", `"`, "\u00a0", " ", "…", "...")

func flat(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(plainQuotes.Replace(s))), " ")
}

// found reports whether quote stands in text, whatever the line breaks, the
// capitals or the style of the quotation marks. A single word proves nothing.
func found(text, quote string) bool {
	quote = strings.Trim(flat(quote), `"'. `)
	return strings.Contains(quote, " ") && strings.Contains(flat(text), quote)
}
