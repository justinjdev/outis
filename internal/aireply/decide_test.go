// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"strings"
	"testing"

	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/history"
)

const said = "Thank you. We have deleted your data. We cannot act on this request. Please send your phone number."

func texasCase(a Answer) Case {
	cfg := &config.Config{AIReplies: config.AIReplies{On: true, APIKey: "k", Allow: []string{"phone"}}}
	for _, l := range Letters {
		cfg.AIReplies.Letters = append(cfg.AIReplies.Letters, Digest(l.ID))
	}
	return Case{Cfg: cfg, Profile: jane(), Answer: a, Text: said, Request: &history.Record{ID: 9, Template: "tdpsa"}}
}

func TestDecide(t *testing.T) {
	removed := Answer{Action: ActionRemoved, Quote: "We have deleted your data."}
	refused := Answer{Action: ActionRefused, Quote: "We cannot act on this request.", Draft: "Please reconsider."}
	details := Answer{Action: ActionDetails, Quote: "Please send your phone number.", Asked: []string{"phone"}, Draft: "Here: [PHONE]"}
	for name, c := range map[string]struct {
		answer Answer
		change func(*Case)
		action string
		letter string
		draft  string // part of it
	}{
		"removed":                         {removed, nil, ActionRemoved, "", ""},
		"removed, sentence made up":       {Answer{Action: ActionRemoved, Quote: "All your data is gone now."}, nil, ActionYou, "", ""},
		"removed, no sentence":            {Answer{Action: ActionRemoved}, nil, ActionYou, "", ""},
		"removed, but wants something":    {Answer{Action: ActionRemoved, Quote: "We have deleted your data.", Asked: []string{"phone"}}, nil, ActionYou, "", ""},
		"removed, sender unverified":      {removed, func(c *Case) { c.Unverified = true }, ActionYou, "", ""},
		"nothing held, sentence made up":  {Answer{Action: ActionNoData, Quote: "We hold no data about you."}, nil, ActionYou, "", ""},
		"nothing held":                    {Answer{Action: ActionNoData, Quote: "We have deleted your data"}, nil, ActionNoData, "", ""},
		"waiting":                         {Answer{Action: ActionWait}, nil, ActionWait, "", ""},
		"form":                            {Answer{Action: ActionFormOnly}, nil, ActionFormOnly, "", ""},
		"form after three replies":        {Answer{Action: ActionFormOnly}, func(c *Case) { c.Automatic = 3 }, ActionYou, "", ""},
		"refused":                         {refused, nil, ActionRefused, LetterAppeal, ""},
		"refused, sentence made up":       {Answer{Action: ActionRefused, Quote: "We never help."}, nil, ActionYou, "", ""},
		"refused with an exemption":       {Answer{Action: ActionRefused, Quote: refused.Quote, Exemption: true}, nil, ActionYou, "", ""},
		"refused twice":                   {refused, func(c *Case) { c.Taken = []string{"appeal:9"} }, ActionYou, "", "Please reconsider."},
		"refused, an older request's":     {refused, func(c *Case) { c.Taken = []string{"appeal:8"} }, ActionRefused, LetterAppeal, ""},
		"refused after three replies":     {refused, func(c *Case) { c.Automatic = 3 }, ActionYou, "", "Please reconsider."},
		"refused, letter not approved":    {refused, func(c *Case) { c.Cfg.AIReplies.Letters = nil }, ActionDraft, "", "section 541.053"},
		"refused outside Texas":           {refused, func(c *Case) { c.Profile.State = "OH" }, ActionDraft, "", "Please reconsider."},
		"refused, asked by another law":   {refused, func(c *Case) { c.Request.Template = "ccpa" }, ActionDraft, "", "Please reconsider."},
		"refused, no request known":       {refused, func(c *Case) { c.Request = nil }, ActionDraft, "", "Please reconsider."},
		"refused, sent by hand":           {refused, func(c *Case) { c.Cfg.Options.SendMode = "manual" }, ActionDraft, "", "section 541.053"},
		"details":                         {details, nil, ActionDetails, LetterDetails, ""},
		"details, one not allowed":        {Answer{Action: ActionDetails, Asked: []string{"phone", "street_address"}}, nil, ActionYou, "", ""},
		"details, one not in the profile": {details, func(c *Case) { c.Profile.Phone, c.Profile.AdditionalPhones = "", nil }, ActionYou, "", "Here: [PHONE]"},
		"details, ID":                     {Answer{Action: ActionDetails, Asked: []string{"name", "government_id"}}, nil, ActionYou, "", ""},
		"details, something else":         {Answer{Action: ActionDetails, Asked: []string{"other"}}, nil, ActionYou, "", ""},
		"details, none named":             {Answer{Action: ActionDetails}, nil, ActionYou, "", ""},
		"details already in the letter":   {Answer{Action: ActionDetails, Asked: []string{"name", "zip"}}, nil, ActionDetails, LetterDetails, ""},
		"birth date slipped into a draft": {Answer{Action: ActionDraft, Asked: []string{"date_of_birth"}, Draft: "Hello"}, nil, ActionYou, "", "Hello"},
		"draft":                           {Answer{Action: ActionDraft, Draft: "Yes, please. [NAME]"}, nil, ActionDraft, "", "Yes, please. Jane Quill Sample"},
		"draft without a draft":           {Answer{Action: ActionDraft}, nil, ActionYou, "", ""},
		"you":                             {Answer{Action: ActionYou, Draft: "I won't send ID."}, nil, ActionYou, "", "I won't send ID."},
	} {
		in := texasCase(c.answer)
		if c.change != nil {
			c.change(&in)
		}
		got := Decide(in)
		if got.Action != c.action || got.Letter != c.letter || !strings.Contains(got.Draft, c.draft) {
			t.Errorf("%s: got %+v, want %s %q with %q", name, got, c.action, c.letter, c.draft)
		}
		if got.Action == ActionYou && got.Reason == "" && c.answer.Action != ActionYou {
			t.Errorf("%s: no reason given", name)
		}
		if got.Letter == "" && c.draft == "" && got.Draft != "" {
			t.Errorf("%s: an unexpected draft %q", name, got.Draft)
		}
	}
}

func TestLetters(t *testing.T) {
	p := config.NamedProfile{ID: "default", Profile: jane()}
	got := letterText(LetterDetails, p.Profile, "January 2, 2027", []string{"phone", "zip"})
	for _, want := range []string{"Thank you for your reply.", "- Phone: (512) 555-0142, 512-555-0177\n", "- ZIP code: 78700\n", "my request of January 2, 2027", "Jane Sample"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	for _, not := range []string{"Main Street", "example.org", "{{", "1980"} {
		if strings.Contains(got, not) {
			t.Errorf("%q in:\n%s", not, got)
		}
	}
	if len(Letters) != 3 || Digest(LetterAppeal) == Digest(LetterOverdue) {
		t.Error("the letters are not told apart")
	}
	cfg := &config.Config{AIReplies: config.AIReplies{Letters: []string{Digest(LetterAppeal)}}}
	if !Approved(cfg, LetterAppeal) || Approved(cfg, LetterOverdue) || Approved(cfg, "nonsense") {
		t.Error("an approval covers the wrong letter")
	}
	for _, l := range Letters {
		if s := Preview(l.ID, p); strings.Contains(s, "{{") || !strings.Contains(s, "[") || strings.Contains(s, "—") {
			t.Errorf("preview of %s:\n%s", l.ID, s)
		}
	}
}

func TestWarnings(t *testing.T) {
	cfg := texasCase(Answer{}).Cfg // phone is allowed
	p := jane()
	for text, want := range map[string]int{
		"Hello, call (512) 555-0142. Jane Sample": 0,
		"See https://acme.example/x":              1,
		"I live at 1 Main St":                     1,
		"Old: old.jane@example.org, acme.co/x":    2,
	} {
		if got := Warnings(cfg, p, text); len(got) != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	for text, blocked := range map[string]bool{
		"Hello":                  false,
		"  ":                     true,
		"Born 02/03/1980":        true,
		"ID X1234567":            true,
		"I am [DATE OF BIRTH]":   true,
		"See section [a] of it.": false,
	} {
		if got := Blocked(p, text); (got != "") != blocked {
			t.Errorf("Blocked(%q) = %q", text, got)
		}
	}
}
