// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
)

// Reply is an answer to a company's email as it would go out.
type Reply struct {
	To, From, Subject, Text string
	Details, Warnings       []string // what Text gives out, and what else to notice
	Verified                bool     // false when Outis couldn't confirm that the company sent the email
}

// planned is an answer that nothing known so far speaks against.
type planned struct {
	message  email.Message
	review   history.AIReview
	verified bool
}

func draftSlot(responseID int64) string { return fmt.Sprintf("draft:%d", responseID) }

// planReply checks everything that can be known before sending, and changes
// nothing.
func planReply(d Deps, p config.NamedProfile, responseID int64, text string, now time.Time) (*state, *planned, error) {
	refuse := func(why string) (*state, *planned, error) { return nil, nil, errors.New(why) }
	if why := Blocked(p.Profile, text); why != "" {
		return refuse(why)
	}
	switch {
	case d.Cfg.Options.DryRun:
		return refuse("sending is off, because Outis is set to a dry run")
	case d.Cfg.IsManualSend(), !d.Cfg.EmailForProfile(p).Configured():
		return refuse("Outis has no mail account to send from. Copy the text into your mail app")
	}
	s, err := load(d, p, now)
	if err != nil {
		return nil, nil, err
	}
	review, err := d.Store.AIReview(responseID, p.ID)
	if err != nil {
		return nil, nil, err
	}
	var reply *history.BrokerResponse
	if responseID < 0 { // the deadline letter answers the newest email
		if review == nil || review.State != history.AIWaiting {
			return refuse("this reply is no longer waiting for you")
		}
		reply = s.newest(review.BrokerID)
	} else if reply, err = d.Store.GetBrokerResponseByID(responseID, p.ID); err != nil {
		return nil, nil, err
	}
	if reply == nil {
		return refuse("its email is no longer stored")
	}
	if review != nil && review.Sent != "" {
		return refuse("this email was already answered")
	}
	if slices.Contains(s.taken[reply.BrokerID], draftSlot(responseID)) {
		return refuse("an answer to this email was already tried, and it may have gone out. Check your Sent mail")
	}
	if left, err := s.budget(); err != nil || left == 0 {
		return nil, nil, errors.Join(errors.New("today's email limit is reached. Try again tomorrow"), err)
	}
	b, ok := s.broker(reply.BrokerID)
	if !ok {
		if slices.ContainsFunc(d.Brokers, func(b broker.Broker) bool { return b.ID == reply.BrokerID }) {
			return refuse("this company is excluded in Settings, so Outis does not write to it")
		}
		return refuse("this company is no longer on the list")
	}
	m, err := s.message(b, *reply, s.request(*reply), text)
	if err != nil {
		return nil, nil, err
	}
	if review == nil { // without a request: nobody read whether the email leaves one open
		review = &history.AIReview{ResponseID: responseID, ProfileID: p.ID, BrokerID: reply.BrokerID, BrokerName: reply.BrokerName, Summary: "You answered this email yourself."}
	}
	return s, &planned{m, *review, !reply.Unverified}, nil
}

// PlanReply returns what SendReply would send, or why it would refuse. It
// sends and changes nothing.
func PlanReply(d Deps, p config.NamedProfile, responseID int64, text string, now time.Time) (Reply, error) {
	_, a, err := planReply(d, p, responseID, text, now)
	if err != nil {
		return Reply{}, err
	}
	r := Reply{To: a.message.To, From: a.message.From, Subject: a.message.Subject, Text: a.message.Body, Details: givenOut(p.Profile, text), Verified: a.verified}
	if d.Cfg.AIReplies.Active() {
		r.Warnings = Warnings(d.Cfg, p.Profile, text)
	} else { // nobody was asked which details to allow, and Details names them
		r.Warnings = linkWarning(text)
	}
	return r, nil
}

// SendReply answers a company's email, once, with what the person approved.
// The caller holds the mail lock.
func SendReply(ctx context.Context, d Deps, p config.NamedProfile, responseID int64, text string, now time.Time) error {
	s, a, err := planReply(d, p, responseID, text, now)
	if err != nil {
		return err
	}
	r := a.review
	final, err := s.send(ctx, r.BrokerID, draftSlot(responseID), a.message)
	if err != nil && (!final || errors.Is(err, errNotTaken)) {
		return err
	}
	if r.State == history.AIQueued {
		r.Letter = "" // this answer goes out in its place
	}
	r.State, r.Sent = history.AISent, text
	if err != nil {
		r.State, r.Sent, r.Draft, r.Reason = history.AIDone, "", text, "Your reply: "+err.Error()+"."
	}
	if saveErr := errors.Join(d.Store.SaveAIReview(&r), d.Store.DismissBrokerResponse(responseID, p.ID)); saveErr != nil {
		if err == nil {
			return fmt.Errorf("your reply went out, but Outis could not record it: %w", saveErr)
		}
		return errors.Join(err, saveErr)
	}
	return err
}

// plain undoes what makes the same text look different to a pattern: special
// spaces, dashes and quotation marks, and characters that can't be seen.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Zs, r):
			return ' '
		case unicode.Is(unicode.Pd, r), r == '\u2212':
			return '-'
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, norm.NFKC.String(plainQuotes.Replace(s)))
}

// loose keeps letters and digits where they are and blanks out the rest.
func loose(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		} else {
			b.WriteString(strings.Repeat(" ", utf8.RuneLen(r)))
		}
	}
	return b.String()
}

// characters finds value however its letters and digits are grouped.
func characters(value string) []*regexp.Regexp {
	var parts []string
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			parts = append(parts, regexp.QuoteMeta(string(r)))
		}
	}
	if len(parts) < 4 {
		return nil
	}
	return []*regexp.Regexp{regexp.MustCompile(`(?i)` + strings.Join(parts, `[\s.\-/]*`))}
}

// anyPhone finds a number in its local and its international form.
func anyPhone(number string) []*regexp.Regexp {
	var b strings.Builder
	for _, r := range number {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	international := strings.HasPrefix(strings.TrimSpace(number), "+") || strings.HasPrefix(digits, "00") || len(digits) == 11 && digits[0] == '1'
	digits = strings.TrimLeft(digits, "0")
	cores := []string{digits}
	if international { // how long the country's code is, isn't known here
		for n := 1; n <= 3 && len(digits)-n >= 8; n++ {
			cores = append(cores, strings.TrimLeft(digits[n:], "0"))
		}
	}
	var out []*regexp.Regexp
	for _, c := range cores {
		if len(c) >= 7 {
			const sep = `[\s().\-/]*`
			out = append(out, regexp.MustCompile(`(?:(?:\+|00)?\d{1,3}`+sep+`)?\(?0?`+sep+strings.Join(strings.Split(c, ""), sep)))
		}
	}
	return out
}

var (
	unitWords    = regexp.MustCompile(`(?i)(?:#|\b(?:apartment|apt|unit|suite|ste|floor)\b).*$`)
	stateAndCode = regexp.MustCompile(`^\S{2,3} \d{4,}$`)
)

// looseAddress finds an address, or the street in it, in text that went
// through loose.
func looseAddress(address string) []*regexp.Regexp {
	address = plain(address)
	parts := []string{address}
	for i, part := range strings.Split(address, ",") {
		part = strings.TrimSpace(unitWords.ReplaceAllString(part, ""))
		if i == 0 || strings.ContainsAny(part, "0123456789") && !stateAndCode.MatchString(part) {
			parts = append(parts, part)
		}
	}
	var out []*regexp.Regexp
	for _, part := range parts {
		part = strings.Join(strings.Fields(loose(part)), " ")
		if !strings.Contains(part, " ") {
			if utf8.RuneCountInString(part) >= 4 && strings.ContainsFunc(part, unicode.IsLetter) {
				out = append(out, wordPattern(part)...)
			}
			continue
		}
		out = append(out, addressPatterns(part)...)
		out = append(out, addressPatterns(fold(part))...)
	}
	return out
}

func statePatterns(p config.Profile) []*regexp.Regexp {
	names := []string{strings.TrimSpace(p.State)}
	if l, ok := p.StateLaw(); ok {
		names = []string{l.Code, l.State}
	}
	var out []*regexp.Regexp
	for _, n := range names {
		if len(n) == 2 { // "in" and "or" are words
			out = append(out, regexp.MustCompile(regexp.QuoteMeta(strings.ToUpper(n))))
		} else {
			out = append(out, wordPattern(n)...)
		}
	}
	return out
}

// givenOut names each of p's details that text contains. A detail that is part
// of another one is not named again.
func givenOut(p config.Profile, text string) []string {
	text = plain(text)
	blanked := loose(text)
	var out []string
	var covered [][]int
	find := func(name, in string, patterns []*regexp.Regexp) {
		matches := detail{patterns: patterns}.in(in)
		fresh := slices.ContainsFunc(matches, func(m []int) bool {
			return !slices.ContainsFunc(covered, func(c []int) bool { return c[0] <= m[0] && m[1] <= c[1] })
		})
		covered = append(covered, matches...)
		if fresh && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	find("your email address", text, emailPatterns(p.Email))
	for _, e := range p.AdditionalEmails {
		find("another email address of yours", text, emailPatterns(e))
	}
	for _, a := range p.PreviousAddresses {
		find("a previous address", blanked, looseAddress(a))
	}
	find("your street address", blanked, looseAddress(p.Address))
	find("your phone number", text, anyPhone(p.Phone))
	for _, n := range p.AdditionalPhones {
		find("another phone number of yours", text, anyPhone(n))
	}
	find("your name", text, fullNamePatterns(p))
	for _, n := range p.NameVariants {
		if strings.Contains(strings.TrimSpace(n), " ") {
			find("another name you have used", text, spellings(`\s+`, n))
		} else {
			find("another name you have used", text, wordPattern(n))
		}
	}
	find("your name", text, slices.Concat(wordPattern(p.FirstName), wordPattern(p.MiddleName), wordPattern(p.LastName)))
	find("your city", text, wordPattern(p.City))
	find("your state", text, statePatterns(p))
	find("your ZIP code", text, characters(p.ZipCode))
	if c := strings.TrimSpace(p.Country); len(c) > 2 {
		find("your country", text, wordPattern(c))
	}
	find("your nationality", text, wordPattern(p.Nationality))
	return out
}
