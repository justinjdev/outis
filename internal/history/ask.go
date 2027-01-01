// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AskKind is one kind of question stored as an approval. internal/mcpserver
// asks it and the Automation page shows it, both by these rules.
type AskKind struct {
	Yes, No string   // the two answers
	Facts   []string // what the question must state, by its JSON name
}

// AskKinds is every question that can be asked. A kind that is not here can be
// neither asked nor approved.
var AskKinds = map[string]AskKind{
	"batch":    {"Allow", "Don't allow", []string{"companies", "details"}},
	"retry":    {"Allow", "Don't allow", []string{"companies", "notes", "text"}},
	"reply":    {"Send", "Don't send", []string{"to", "from", "text"}},
	"letters":  {"Send", "Don't send", []string{"from", "count", "companies", "details"}},
	"everyone": {"Send", "Don't send", []string{"from", "count", "details"}},
	"profile":  {"Save", "Don't save", []string{"changes"}},
	"settings": {"Save", "Don't save", []string{"changes"}},
	"file":     {"File", "Don't file", []string{"from", "companies"}},
	"sort":     {"Change", "Don't change", []string{"from", "companies", "changes"}},
}

// AskFacts is a question as its JSON names: each fact's values, and a count as
// its digits, empty for none.
type AskFacts map[string][]string

// Explains reports whether a question of this kind says all it must. A list
// with a blank entry doesn't.
func (f AskFacts) Explains(kind string) bool {
	k, ok := AskKinds[kind]
	return ok && !slices.ContainsFunc(append([]string{"title"}, k.Facts...), func(name string) bool {
		return len(f[name]) == 0 || slices.ContainsFunc(f[name], func(v string) bool { return strings.TrimSpace(v) == "" })
	})
}

// HiddenRune reports a character a person reading the text would not see, or
// that reorders what they see: control, zero-width, bidirectional, tag,
// private-use and unassigned ones. Newline and tab are not hidden.
func HiddenRune(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	return !unicode.IsGraphic(r) || r == '\u2800' || unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// HasHidden reports whether approving s as it looks would approve something else.
func HasHidden(s string) bool { return !utf8.ValidString(s) || strings.ContainsFunc(s, HiddenRune) }
