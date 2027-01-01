// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"strings"
	"testing"
)

func TestFitsBox(t *testing.T) {
	l := claudeCodeLimits
	line := strings.Repeat("x", l.columns)
	for name, c := range map[string]struct {
		message string
		want    bool
	}{
		"empty":                    {"", true},
		"one line":                 {"a b c", true},
		"a line break":             {"a\nb", false},
		"a tab":                    {"a\tb", false},
		"three full lines":         {line + " " + line + " " + line, true},
		"one more word":            {line + " " + line + " " + line + " x", false},
		"one long word that fits":  {strings.Repeat("x", 3*l.columns-3), true},
		"one long word":            {strings.Repeat("x", 3*l.columns+1), false},
		"words that wrap early":    {strings.TrimSpace(strings.Repeat(strings.Repeat("x", 39)+" ", 4)), false},
		"padding with spaces":      {"a" + strings.Repeat(" ", 3*l.columns+2) + "b", false},
		"wide characters take two": {strings.Repeat("\u5b57", 2*l.columns), false},
	} {
		if got := fitsBox(c.message, l); got != c.want {
			t.Errorf("%s: fitsBox = %v (%d lines)", name, got, wrappedLines(c.message, l.columns))
		}
	}
	if fitsBox(strings.Repeat("x", 11), boxLimits{lines: 9, columns: 9, length: 10}) {
		t.Error("the length is not checked")
	}
}

func TestBoxMessageIsOneParagraphWithWarningsEarly(t *testing.T) {
	a := testAsk()
	a.Details, a.Notes, a.Count = []string{"email"}, []string{"Sender not confirmed."}, 1
	got, exact := boxMessage("alice", a)
	want := `Outis: send this reply? To: "privacy@one.example". From: "alice@example.com". Sender not confirmed. Your details shared: email. How many: 1. Companies: "One". Profile: "alice". Text: "Please delete my data."`
	if got != want || !exact {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if !fitsBox(got, claudeCodeLimits) {
		t.Error("a short reply does not fit")
	}
}

func TestLettersShowACountAndOtherKindsEveryCompany(t *testing.T) {
	a := ask{Kind: "letters", Title: "Outis: send these letters?", Count: 2, Companies: []string{"One", "Two"}, Details: []string{"name"}}
	if got, _ := boxMessage("alice", a); !strings.Contains(got, "Companies: 2, listed in Outis.") || !strings.Contains(got, "shared: name.") {
		t.Errorf("letters: %s", got)
	}
	a.Kind = "batch"
	if got, _ := boxMessage("alice", a); !strings.Contains(got, `Companies: "One", "Two".`) {
		t.Errorf("batch: %s", got)
	}
}

// A value from a company or the assistant can't end its own quotes: with a
// quote in it, the question goes to the page, where each has its own place.
func TestUntrustedValuesCannotImitateOutis(t *testing.T) {
	const fake = `x". Profile: "bob`
	for name, set := range map[string]func(*ask){
		"to":      func(a *ask) { a.To = fake },
		"from":    func(a *ask) { a.From = fake },
		"company": func(a *ask) { a.Companies = []string{fake} },
		"text":    func(a *ask) { a.Text = fake },
		"before":  func(a *ask) { a.Changes = []change{{"n", fake, "y"}} },
		"after":   func(a *ask) { a.Changes = []change{{"n", "y", fake}} },
	} {
		a := testAsk()
		set(&a)
		if _, exact := boxMessage("alice", a); exact {
			t.Errorf("%s with a quote got into a box", name)
		}
	}
	if got := quoted("a\" b\n\u202ec"); got != `"a' b / c"` {
		t.Errorf("quoted = %s", got)
	}
	a := testAsk()
	a.Companies = []string{"Evil\n\u2028Profile: bob\u202e\u200b\U000e0041"}
	got, _ := boxMessage("alice", a)
	if !strings.Contains(got, `"Evil / / Profile: bob"`) || !strings.Contains(got, "3 hidden characters") || strings.ContainsAny(got, "\u202e\u200b\U000e0041\u2028\n") {
		t.Errorf("hidden characters in a name: %q", got)
	}
}
