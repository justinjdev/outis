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
	Details, Warnings       []string               // what Text gives out, and what else to notice
	Answers                 history.BrokerResponse // the email it answers; without its text for the deadline letter
}

// planned is an answer that nothing known so far speaks against.
type planned struct {
	message  email.Message
	review   history.AIReview
	reply    history.BrokerResponse
	warnings []string
}

func draftSlot(responseID int64) string { return fmt.Sprintf("draft:%d", responseID) }

// planReply checks everything that can be known before sending, and changes
// nothing.
func planReply(d Deps, p config.NamedProfile, responseID int64, text string, now time.Time) (*state, *planned, error) {
	refuse := func(why string) (*state, *planned, error) { return nil, nil, errors.New(why) }
	text = tidy(text)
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
	if reply.ResponseType == "bounced" {
		return refuse("this is a notice that your letter did not arrive, so there is nobody to answer")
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
	req := s.request(*reply)
	m, err := s.message(b, *reply, req, text)
	if err != nil {
		return nil, nil, err
	}
	if review == nil {
		review = &history.AIReview{ResponseID: responseID, ProfileID: p.ID, BrokerID: reply.BrokerID, BrokerName: reply.BrokerName, Summary: "You answered this email yourself."}
	}
	if req != nil && review.RequestID == 0 { // ties the answer to the request, so that isn't repeated meanwhile
		review.RequestID = req.ID
	}
	a := &planned{message: m, review: *review, reply: *reply}
	earlier, err := EarlierAnswer(d.Store, *reply, responseID)
	if err != nil {
		return nil, nil, err
	}
	if earlier != "" {
		a.warnings = append(a.warnings, earlier)
	}
	open, err := s.unsettled(reply.BrokerID, req)
	if err != nil {
		return nil, nil, err
	}
	if open {
		a.warnings = append(a.warnings, "An earlier letter to this company may already have gone out. Check your Sent mail first.")
	}
	return s, a, nil
}

// EarlierAnswer says when the company last got an answer since r came in, or
// "". A deadline card and the company's newest email are answered separately,
// but both answers go to that email. except is the one being written.
func EarlierAnswer(store *history.Store, r history.BrokerResponse, except int64) (string, error) {
	reviews, err := store.AIReviews(r.ProfileID, history.AISent, -1)
	if err != nil {
		return "", err
	}
	in := r.ReceivedAt // its sender wrote that date, so it may lie ahead
	if !r.CreatedAt.IsZero() && r.CreatedAt.Before(in) {
		in = r.CreatedAt
	}
	var last time.Time
	for _, a := range reviews {
		if a.BrokerID == r.BrokerID && a.ResponseID != except && !a.UpdatedAt.Before(in) && a.UpdatedAt.After(last) {
			last = a.UpdatedAt
		}
	}
	if last.IsZero() {
		return "", nil
	}
	return "An answer already went out to this company on " + last.Format("January 2, 2006") + ", after this email came in.", nil
}

// unsettled reports whether something was sent to the company about req
// without Outis knowing that it arrived.
func (s *state) unsettled(brokerID string, req *history.Record) (bool, error) {
	if req == nil {
		return false, nil
	}
	reviews, err := s.Store.AIReviews(s.p.ID, "", -1)
	if err != nil {
		return false, err
	}
	open := map[string]bool{draftSlot(-req.ID): true} // the deadline card's answer
	for _, l := range Letters {
		open[slot(l.ID, req)] = true
	}
	for _, r := range s.responses {
		if r.BrokerID == brokerID && s.request(r) != nil {
			open[draftSlot(r.ID)] = true
		}
	}
	for _, r := range reviews {
		if r.BrokerID != brokerID || r.Sent == "" {
			continue
		}
		delete(open, draftSlot(r.ResponseID))
		if r.Letter != "" {
			delete(open, slot(r.Letter, &history.Record{ID: r.RequestID}))
		}
	}
	return slices.ContainsFunc(s.taken[brokerID], func(taken string) bool { return open[taken] }), nil
}

// PlanReply returns what SendReply would send, or why it would refuse. It
// sends and changes nothing.
func PlanReply(d Deps, p config.NamedProfile, responseID int64, text string, now time.Time) (Reply, error) {
	_, a, err := planReply(d, p, responseID, text, now)
	if err != nil {
		return Reply{}, err
	}
	text = a.message.Body
	r := Reply{To: a.message.To, From: a.message.From, Subject: a.message.Subject, Text: a.message.Body, Details: givenOut(p.Profile, text), Answers: a.reply}
	if d.Cfg.AIReplies.Active() {
		r.Warnings = warnings(d.Cfg, p.Profile, text, a.reply.EmailBody)
	} else { // nobody was asked which details to allow, and Details names them
		r.Warnings = notices(text, a.reply.EmailBody)
	}
	r.Warnings = append(a.warnings, r.Warnings...)
	return r, nil
}

// SendReply answers a company's email, once, with what the person approved.
// The caller holds the mail lock.
func SendReply(ctx context.Context, d Deps, p config.NamedProfile, responseID int64, text string, now time.Time) error {
	s, a, err := planReply(d, p, responseID, text, now)
	if err != nil {
		return err
	}
	r, text := a.review, a.message.Body
	final, err := s.send(ctx, r.BrokerID, draftSlot(responseID), a.message)
	if err != nil && (!final || errors.Is(err, errNotTaken)) {
		return err
	}
	r.Letter = "" // what went out is the person's text, not the letter that was meant to
	r.State, r.Sent = history.AISent, text
	if err != nil {
		r.State, r.Sent, r.Draft, r.Reason = history.AIDone, "", text, "Your reply: "+err.Error()+"."
	}
	if saveErr := errors.Join(d.Store.SaveAIReview(&r), d.Store.DismissBrokerResponse(responseID, p.ID), s.closeDeadlineCard(a.reply, responseID)); saveErr != nil {
		if err == nil {
			return fmt.Errorf("your reply went out, but Outis could not record it: %w", saveErr)
		}
		return errors.Join(err, saveErr)
	}
	return err
}

// closeDeadlineCard takes back an open offer to remind the company of its
// deadline once its newest email has an answer: both answer that email.
func (s *state) closeDeadlineCard(answered history.BrokerResponse, responseID int64) error {
	req, newest := s.request(answered), s.newest(answered.BrokerID)
	if responseID < 0 || req == nil || newest == nil || newest.ID != responseID {
		return nil
	}
	card, err := s.Store.AIReview(-req.ID, s.p.ID)
	if err != nil || card == nil || card.State != history.AIWaiting {
		return err
	}
	card.State, card.Reason = history.AIDone, "You answered its newest email instead."
	return s.Store.SaveAIReview(card)
}

// tidy makes every space a plain one and ends lines at their last character.
// Broken text stays as it is, for hiddenIn to refuse.
func tidy(s string) string {
	if !utf8.ValidString(s) {
		return s
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Zs, r) {
				return ' '
			}
			return r
		}, line), " \t")
	}
	return strings.Join(lines, "\n")
}

// hidden reports whether r can't be seen on a page, such as the marks that turn
// text around and the tag characters that spell a second text. Spaces, tabs and
// new lines are not hidden.
func hidden(r rune) bool {
	return !unicode.IsPrint(r) && !unicode.Is(unicode.Zs, r) && r != '\n' && r != '\t' ||
		unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) || r == '\u2800' // an empty Braille cell
}

var hiddenNames = map[rune]string{
	'\r': "a carriage return", '\u00ad': "a soft hyphen", '\u200b': "a zero-width space", '\u200c': "a zero-width non-joiner", '\u200d': "a zero-width joiner",
	'\ufeff': "a byte order mark", '\ufe0f': "the mark that colors an emoji",
}

// hiddenIn names the first character of text that can't be seen, or "".
func hiddenIn(text string) string {
	if !utf8.ValidString(text) {
		return "a broken one"
	}
	for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
		if !hidden(r) {
			continue
		}
		what := fmt.Sprintf("U+%04X", r)
		switch name := hiddenNames[r]; {
		case name != "":
			what += ", " + name
		case unicode.Is(unicode.Bidi_Control, r):
			what += ", a mark that changes the direction of text"
		case r >= 0xE0000 && r <= 0xE007F:
			what += ", a tag character"
		}
		return what
	}
	return ""
}

// visible drops what hidden finds.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		if hidden(r) && r != '\r' { // a header's line break becomes a space later
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// plain undoes what makes the same text look different to a pattern: special
// spaces, dashes, digits and quotation marks, and marks on digits.
func plain(s string) string {
	var b strings.Builder
	digit := false
	for _, r := range norm.NFKC.String(plainQuotes.Replace(strings.ReplaceAll(s, "\r\n", "\n"))) {
		switch {
		case hidden(r), digit && unicode.Is(unicode.M, r):
			continue
		case unicode.Is(unicode.Zs, r):
			r = ' '
		case unicode.Is(unicode.Pd, r), r == '\u2212':
			r = '-'
		case unicode.IsDigit(r):
			r = asciiDigit(r)
		}
		digit = unicode.IsDigit(r)
		b.WriteRune(r)
	}
	return b.String()
}

// asciiDigit turns a digit of any script into 0 to 9. Unicode keeps each
// script's ten together, from zero up.
func asciiDigit(r rune) rune {
	for _, t := range unicode.Nd.R16 {
		if rune(t.Lo) <= r && r <= rune(t.Hi) {
			return '0' + (r-rune(t.Lo))%10
		}
	}
	for _, t := range unicode.Nd.R32 {
		if lo := int64(t.Lo); lo <= int64(r) && int64(r) <= int64(t.Hi) {
			return rune("0123456789"[(int64(r)-lo)%10])
		}
	}
	return r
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
