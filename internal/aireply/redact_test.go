// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/config"
)

func jane() config.Profile {
	return config.Profile{FirstName: "Jane", MiddleName: "Quill", LastName: "Sample", Email: "jane@example.com", AdditionalEmails: []string{"old.jane@example.org"},
		NameVariants: []string{"Janie Tester"}, Phone: "(512) 555-0142", AdditionalPhones: []string{"512-555-0177"}, Address: "1 Main Street Apt 4", City: "Sampleville", State: "TX", ZipCode: "78700",
		PreviousAddresses: []string{"22 Oak Avenue, Oldtown, TX 78701"}, DateOfBirth: "1980-02-03", NationalID: "X1234567",
		AdvertisingIDs: []config.AdvertisingID{{Label: "phone", ID: "38400000-8cf0-11bd-b23e-10b96e40000d"}}}
}

func TestHideReplacesDetailsInCommonSpellings(t *testing.T) {
	for in, want := range map[string]string{
		"Dear Jane Sample,":                       "Dear [NAME],",
		"Dear JANE SAMPLE,":                       "Dear [NAME],",
		"Dear Jane Quill Sample,":                 "Dear [NAME],",
		"Dear Jane Q. Sample,":                    "Dear [NAME],",
		"Record: Sample, Jane":                    "Record: [NAME]",
		"Hi Jane!":                                "Hi [FIRST NAME]!",
		"hi jane":                                 "hi [FIRST NAME]",
		"Ms. Sample":                              "Ms. [LAST NAME]",
		"also Janie Tester":                       "also [OTHER NAME 1]",
		"for JANE@Example.com.":                   "for [EMAIL].",
		"old.jane@example.org":                    "[OTHER EMAIL 1]",
		"call 512.555.0142":                       "call [PHONE]",
		"call +1 (512) 555 0142":                  "call [PHONE]",
		"call 5125550177":                         "call [OTHER PHONE 1]",
		"at 1 Main St, Apt 4":                     "at [ADDRESS]",
		"at 1 MAIN STREET":                        "at [ADDRESS]",
		"at 22 Oak Ave., Oldtown TX 78701":        "at [PREVIOUS ADDRESS 1]",
		"in Sampleville, TX 78700-1234":           "in [CITY], TX [ZIP]",
		"born 02/03/1980":                         "born [DATE OF BIRTH]",
		"born February 3, 1980":                   "born [DATE OF BIRTH]",
		"ID X1234567":                             "ID [ID NUMBER]",
		"38400000-8CF0-11BD-B23E-10B96E40000D":    "[ADVERTISING ID]",
		"https://a.example/x?email=jane@b.c&t=9":  "[LINK a.example]",
		"see www.acme.example/form.":              "see [LINK www.acme.example].",
		"go to acme.example/optout?id=77 now":     "go to [LINK acme.example] now",
		"Samples were janitorial, order 15125550": "Samples were janitorial, order 15125550",
		"the Texas law, section 541.051":          "the Texas law, section 541.051",
	} {
		if got := Hide(jane(), in); got != want {
			t.Errorf("Hide(%q) = %q, want %q", in, got, want)
		}
	}
}

// Names that are also words: the capitalized form goes, the word stays.
func TestHideLeavesOrdinaryWords(t *testing.T) {
	p := config.Profile{FirstName: "Will", LastName: "Grace", Email: "w@example.com"}
	if got, want := Hide(p, "Dear Will Grace, we will do it by the grace period."), "Dear [NAME], we will do it by the grace period."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := Hide(config.Profile{FirstName: "Jo", LastName: ""}, "nothing here"); got != "nothing here" {
		t.Errorf("an empty name changed the text: %q", got)
	}
}

func TestHideFindsNamesWrittenWithoutAccents(t *testing.T) {
	p := config.Profile{FirstName: "Māris", LastName: "Bērziņš", Email: "m@example.com"}
	for _, in := range []string{"Māris Bērziņš", "Maris Berzins"} {
		if got := Hide(p, in); got != "[NAME]" {
			t.Errorf("Hide(%q) = %q", in, got)
		}
	}
}

func TestFillPutsDetailsBackButNeverIDs(t *testing.T) {
	got := Fill(jane(), "I am [NAME], [EMAIL], [OTHER EMAIL 1], [PHONE], [ADDRESS]. Born [DATE OF BIRTH], [ID NUMBER], [ADVERTISING ID].")
	want := "I am Jane Quill Sample, jane@example.com, old.jane@example.org, (512) 555-0142, 1 Main Street Apt 4. Born [DATE OF BIRTH], [ID NUMBER], [ADVERTISING ID]."
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := Fill(config.Profile{FirstName: "Jane"}, "call [PHONE]"); got != "call [PHONE]" {
		t.Errorf("a detail the profile lacks: %q", got)
	}
}

func TestCleanDropsTheQuotedLetter(t *testing.T) {
	for name, body := range map[string]string{
		"gmail":     "We deleted it.\n\nOn Mon, Dec 1, 2026 at 9:00 AM Jane Sample <jane@example.com> wrote:\n> Delete all personal data",
		"outlook":   "We deleted it.\n\nFrom: Jane Sample <jane@example.com>\nSent: Monday, December 1, 2026 9:00 AM\nTo: Privacy\nSubject: Request\n\nDelete all personal data",
		"separator": "We deleted it.\n-----Original Message-----\nDelete all personal data",
		"html":      "<html><style>p{}</style><p>We <b>deleted</b> it.</p><blockquote>Delete all personal data</blockquote></html>",
	} {
		if got := strings.TrimSpace(Clean(body)); got != "We deleted it." {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := Clean("> Delete all personal data"); got != "" {
		t.Errorf("only a quote: %q", got)
	}
	if n := len([]rune(Clean(strings.Repeat("word ", 10000)))); n > maxText+20 {
		t.Errorf("a long email is not cut: %d", n)
	}
}

func TestFoundIgnoresLayout(t *testing.T) {
	text := "Hello. We’ve  removed\n your data from our systems. Bye."
	for quote, want := range map[string]bool{
		"We've removed your data from our systems.": true,
		"we’ve removed your data from our systems":  true,
		"\"We've removed your data\"":               true,
		"We have removed your data":                 false,
		"":                                          false,
		"Bye.":                                      false, // one word proves nothing
	} {
		if got := found(text, quote); got != want {
			t.Errorf("found(%q) = %v", quote, got)
		}
	}
}
