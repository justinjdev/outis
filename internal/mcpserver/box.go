// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/justinjdev/outis/internal/history"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ask is the question a person answers before a tool acts. Title and the names
// in Details and Changes are Outis's own words; a value from a company, an
// email or the assistant inside a Note goes through quoted.
type ask struct {
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	To        string   `json:"to,omitempty"`
	From      string   `json:"from,omitempty"`
	Count     int      `json:"count,omitempty"`
	Companies []string `json:"companies,omitempty"`
	Details   []string `json:"details,omitempty"` // which of the person's details it gives
	Text      string   `json:"text,omitempty"`    // shown whole, never cut
	Changes   []change `json:"changes,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	// State is a digest of everything else the action depends on. It is never shown.
	State string `json:"state,omitempty"`

	// page is added to the preview the Automation page reads, for what the box only sums up.
	page map[string]any
}

type change struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// askWords are the two choices per kind. A kind that is not here cannot be asked.
var askWords = map[string]struct{ yes, no string }{
	"batch":    {"Allow", "Don't allow"},
	"retry":    {"Allow", "Don't allow"},
	"reply":    {"Send", "Don't send"},
	"letters":  {"Send", "Don't send"},
	"everyone": {"Send", "Don't send"},
	"profile":  {"Save", "Don't save"},
	"settings": {"Save", "Don't save"},
	"file":     {"File", "Don't file"},
}

const (
	boxKey   = "approve"
	boxField = "decision"
)

// canShowBox follows the SDK: an empty elicitation object means forms.
func canShowBox(c *mcp.ClientCapabilities) bool {
	return c != nil && c.Elicitation != nil && (c.Elicitation.Form != nil || c.Elicitation.URL == nil)
}

func boxQuestion(message, kind string) *mcp.ElicitParams {
	w := askWords[kind]
	return &mcp.ElicitParams{Message: message, RequestedSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			boxField: map[string]any{"type": "string", "title": "Your answer", "enum": []string{w.yes, w.no}},
		},
		"required": []string{boxField},
	}}
}

type boxAnswer int

const (
	boxClosed boxAnswer = iota // no answer: running out of time looks the same
	boxYes
	boxNo
)

// readAnswer does not trust the client to have checked the schema: anything
// but an accept with the exact yes word is a no.
func readAnswer(kind string, r mcp.InputResponse) boxAnswer {
	res, ok := r.(*mcp.ElicitResult)
	if !ok || res == nil || res.Action == "cancel" {
		return boxClosed
	}
	if v, ok := res.Content[boxField].(string); ok && res.Action == "accept" && v == askWords[kind].yes {
		return boxYes
	}
	return boxNo
}

// boxMessage is the whole text of the box: one paragraph, warnings before
// lesser facts. A line break in the text stays one, so fitsBox refuses it.
func boxMessage(profileID string, a ask) string {
	a, hidden := a.shown()
	parts := []string{a.Title}
	add := func(format string, v ...any) { parts = append(parts, fmt.Sprintf(format, v...)) }
	if a.To != "" {
		add("To: %s.", quoted(a.To))
	}
	if a.From != "" {
		add("From: %s.", quoted(a.From))
	}
	parts = append(parts, a.Notes...)
	if hidden > 0 {
		add("%d hidden characters are left out here but are still in the original.", hidden)
	}
	for _, c := range a.Changes {
		add("%s: from %s to %s.", c.Name, inQuotes(c.Before), inQuotes(c.After))
	}
	if a.Count > 0 {
		add("How many: %d.", a.Count)
	}
	switch {
	case len(a.Companies) == 0:
	case a.Kind == "letters" || a.Kind == "everyone": // can be hundreds
		add("Companies: %d, listed in Outis.", len(a.Companies))
	default:
		names := make([]string, len(a.Companies))
		for i, c := range a.Companies {
			names[i] = quoted(c)
		}
		add("Companies: %s.", strings.Join(names, ", "))
	}
	if len(a.Details) > 0 {
		add("Your details shared: %s.", strings.Join(a.Details, ", "))
	}
	add("Profile: %s.", quoted(profileID))
	if a.Text != "" {
		label := "Text"
		if a.Kind == "retry" {
			label = "The assistant's reason"
		}
		add("%s: %s", label, inQuotes(a.Text))
	}
	return strings.Join(parts, " ")
}

// boxLimits is how much of a message an app shows at once. A person can't
// unfold the rest, so anything longer is approved on the Automation page.
type boxLimits struct{ lines, columns, length int }

// claudeCodeLimits were measured in Claude Code 2.1.358: 3 wrapped lines and
// then "+N more lines". Used for every app until another one is measured.
var claudeCodeLimits = boxLimits{lines: 3, columns: 76, length: 3000}

// fitsBox reports whether a person sees the whole message, which must be one
// paragraph.
func fitsBox(message string, limits boxLimits) bool {
	return !strings.ContainsAny(message, "\n\t") && len(utf16.Encode([]rune(message))) <= limits.length && wrappedLines(message, limits.columns) <= limits.lines
}

// wrappedLines counts a paragraph's lines on screen, rounding up: words move to
// the next line whole, and a character beyond Latin, Greek, Cyrillic and the
// like counts as two columns.
func wrappedLines(message string, columns int) int {
	lines, used := 1, 0
	for i, word := range strings.Split(message, " ") {
		width := 0
		for _, r := range word {
			width++
			if r >= 0x1100 {
				width++
			}
		}
		if i > 0 {
			used++ // the space
		}
		if used > 0 && used+width > columns {
			lines++
			used = 0
		}
		for width > columns {
			lines++
			width -= columns - 1 // a wide character may not fit the last column
		}
		used += width
	}
	return lines
}

// quoted marks where a value from outside starts and ends.
func quoted(v string) string {
	v, _ = oneLine(v)
	return inQuotes(v)
}

// inQuotes keeps line breaks: a box can't show those, so fitsBox refuses them.
func inQuotes(v string) string { return `"` + strings.ReplaceAll(v, `"`, "'") + `"` }

// hidesText reports whether the words the person is asked to approve hold
// anything they can't see. Those are refused, never cleaned up: what is shown
// must be what is sent or saved.
func (a ask) hidesText() bool {
	return history.HasHidden(a.Text) || slices.ContainsFunc(a.Changes, func(c change) bool { return history.HasHidden(c.After) })
}

// shown is the ask as a person sees it, without State, and how many hidden
// characters were left out of names and labels. Text and After stay as they
// are; see hidesText.
func (a ask) shown() (ask, int) {
	hidden := 0
	one := func(v string) string {
		v, n := oneLine(v)
		hidden += n
		return v
	}
	list := func(in []string) []string {
		var out []string
		for _, v := range in {
			out = append(out, one(v))
		}
		return out
	}
	a.Title, a.To, a.From = one(a.Title), one(a.To), one(a.From)
	a.Companies, a.Details, a.Notes = list(a.Companies), list(a.Details), list(a.Notes)
	var changes []change
	for _, c := range a.Changes {
		before, n := visible(c.Before)
		hidden += n
		changes = append(changes, change{one(c.Name), before, c.After})
	}
	a.Changes = changes
	a.State, a.page = "", nil
	return a, hidden
}

// oneLine is for values that sit on one of Outis's own lines.
func oneLine(v string) (string, int) {
	v, n := visible(v)
	v = strings.ReplaceAll(strings.TrimSpace(v), "\n", " / ")
	return strings.Join(strings.Fields(v), " "), n
}

// visible turns every kind of line break into \n and drops hidden characters,
// counting them.
func visible(v string) (string, int) {
	hidden := 0
	v = strings.ReplaceAll(v, "\r\n", "\n")
	v = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune("\r\v\f\u0085\u2028\u2029", r):
			return '\n'
		case history.HiddenRune(r):
			hidden++
			return -1
		}
		return r
	}, v)
	return v, hidden
}
