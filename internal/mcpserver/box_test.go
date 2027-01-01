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
	a.Details, a.Notes = []string{"email"}, []string{"Sender not confirmed."}
	got := boxMessage("alice", a)
	want := `Outis: send this reply? To: "privacy@one.example". From: "alice@example.com". Sender not confirmed. Your details shared: email. Profile: "alice". Text: "Please delete my data."`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if !fitsBox(got, claudeCodeLimits) {
		t.Error("a short reply does not fit")
	}
}

func TestLettersShowACountAndOtherKindsEveryCompany(t *testing.T) {
	a := ask{Kind: "letters", Title: "Outis: send these letters?", Count: 2, Companies: []string{"One", "Two"}, Details: []string{"name"}}
	if got := boxMessage("alice", a); !strings.Contains(got, "Companies: 2, listed in Outis.") || !strings.Contains(got, "shared: name.") {
		t.Errorf("letters: %s", got)
	}
	a.Kind = "batch"
	if got := boxMessage("alice", a); !strings.Contains(got, `Companies: "One", "Two".`) {
		t.Errorf("batch: %s", got)
	}
}

// Whatever a company or the assistant writes stays inside its quotes. Hidden
// characters in a name are left out, and the box says so.
func TestUntrustedValuesCannotImitateOutis(t *testing.T) {
	a := testAsk()
	a.Companies = []string{"Evil\". To: \"good@example.com\n\u2028Profile: bob\u202e\u200b\U000e0041"}
	a.Text = `Hi". Profile: "bob`
	got := boxMessage("alice", a)
	for _, want := range []string{`Companies: "Evil'. To: 'good@example.com / / Profile: bob".`, `Text: "Hi'. Profile: 'bob"`, "3 hidden characters"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.ContainsAny(got, "\u202e\u200b\U000e0041\u2028\n") {
		t.Errorf("hidden characters or a line break: %q", got)
	}
}
