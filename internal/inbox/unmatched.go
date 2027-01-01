// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package inbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/justinjdev/outis/internal/history"
)

// privacyPlatforms answer data requests on a company's behalf from their own
// domain, so their mail names no broker.
var privacyPlatforms = []string{
	"onetrust.com", "zendesk.com", "freshdesk.com", "atlassian.net", "atlassian.com", "transcend.io",
	"datagrail.io", "trustarc.com", "securiti.ai", "ketch.com", "osano.com",
}

var privacySubject = regexp.MustCompile(`(?i)privacy|data (subject|request|protection|deletion)|erasure|delet|opt.?out|gdpr|ccpa|dsar|your request|ticket|case #`)

// looksLikeReply is a cheap envelope check for mail that may answer a request
// but matched no broker: a privacy platform's domain or a privacy-ish subject.
// It only decides what is offered to a person, never what is stored.
func looksLikeReply(e Email) bool {
	for _, p := range privacyPlatforms {
		if hostIs(e.FromDomain, p) {
			return true
		}
	}
	return privacySubject.MatchString(e.Subject)
}

func (m *Monitor) unmatchedKeep(store *history.Store, days int) (func(Email) bool, error) {
	matcher, err := loadAccountMatcher(store, days)
	if err != nil {
		return nil, err
	}
	stored, err := store.RepliesByMessageID()
	if err != nil {
		return nil, err
	}
	known := func(e Email) bool { // one of our own letters, or filed before and left in INBOX
		id := history.NormalizeMessageID(e.MessageID)
		same, ok := stored[id]
		if !ok {
			_, ok = m.threads[id]
			return ok
		}
		// its sender picked that ID, so another email can have it too
		return slices.ContainsFunc(same, func(r history.BrokerResponse) bool {
			return r.EmailFrom == e.From && r.EmailSubject == e.Subject && (r.ReceivedAt.IsZero() || r.ReceivedAt.Equal(e.ReceivedAt))
		})
	}
	return func(e Email) bool {
		return !fromBroker(e) && e.MessageID != "" && !known(e) && looksLikeReply(e) && (matcher == nil || !matcher.matches(e))
	}, nil
}

// Unmatched returns recent INBOX mail that looks like a reply to a request but
// matched no broker, with bodies, for a person to attach to one (AttachReply).
// Nothing is stored.
func (m *Monitor) Unmatched(ctx context.Context, store *history.Store, days int) ([]Email, error) {
	m.LoadThreads(store)
	keep, err := m.unmatchedKeep(store, days)
	if err != nil {
		return nil, err
	}
	return m.fetchMatching(ctx, m.config.Folder, days, keep)
}

// UnmatchedByID returns one message of Unmatched. The sender picks the
// Message-ID, so several can have the same one: pick, the Pick of the message
// meant, tells them apart. Without it the first is returned, and ambiguous is
// true when another one differs. Only messages with the same header as the one
// returned are downloaded.
func (m *Monitor) UnmatchedByID(ctx context.Context, store *history.Store, days int, messageID, pick string) (found Email, ambiguous bool, err error) {
	m.LoadThreads(store)
	keep, err := m.unmatchedKeep(store, days)
	if err != nil {
		return Email{}, false, err
	}
	want := history.NormalizeMessageID(messageID)
	header, _, _ := strings.Cut(pick, ".")
	wanted := 0
	emails, err := m.fetchMatching(ctx, m.config.Folder, days, func(e Email) bool {
		if history.NormalizeMessageID(e.MessageID) != want || !keep(e) {
			return false
		}
		if header == "" {
			header = e.headerDigest()
		}
		if e.headerDigest() != header {
			ambiguous = true
			return false
		}
		wanted++
		return true
	})
	switch {
	case err != nil:
		return Email{}, false, err
	case wanted == 0:
		return Email{}, false, ErrNoSuchReply
	case len(emails) != wanted:
		return Email{}, false, errors.New("could not download the message")
	}
	at := 0
	if pick != "" {
		if at = slices.IndexFunc(emails, func(e Email) bool { return e.Pick() == pick }); at < 0 {
			return Email{}, false, ErrNoSuchReply
		}
	}
	found = emails[at]
	return found, ambiguous || slices.ContainsFunc(emails, func(e Email) bool { return e.Digest() != found.Digest() }), nil
}

// Digest identifies the whole email. It is taken over the bytes: encoded as
// text, two addresses with broken characters would look alike.
func (e Email) Digest() string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q", append([]string{e.MessageID, e.From, e.FromName, e.Subject, e.Body, e.HTMLBody, e.InReplyTo,
		strconv.FormatInt(e.ReceivedAt.UnixNano(), 10)}, e.References...))))
}

func (e Email) headerDigest() string {
	e.Body, e.HTMLBody = "", ""
	return e.Digest()
}

// Pick names one listed email for UnmatchedByID.
func (e Email) Pick() string { return e.headerDigest() + "." + e.Digest() }

// ErrNoSuchReply is AttachReply finding no unmatched message with that id.
var ErrNoSuchReply = errors.New("no unmatched message with that Message-ID")

// AttachReply files the message with this Message-ID under brokerID as if that
// broker had sent it. A person chose the broker, so the sender counts as
// vouched for; the reply's own Message-ID is kept so its thread matches later.
func (m *Monitor) AttachReply(ctx context.Context, store *history.Store, days int, messageID, brokerID string) (ClassifiedResponse, error) {
	var target string
	for _, b := range m.brokers {
		if b.ID == brokerID {
			target = b.Name
			break
		}
	}
	if target == "" {
		return ClassifiedResponse{}, fmt.Errorf("unknown broker %q", brokerID)
	}
	m.LoadThreads(store)
	keep, err := m.unmatchedKeep(store, days)
	if err != nil {
		return ClassifiedResponse{}, err
	}
	want := history.NormalizeMessageID(messageID)
	emails, err := m.fetchMatching(ctx, m.config.Folder, days, func(e Email) bool {
		return history.NormalizeMessageID(e.MessageID) == want && keep(e)
	})
	if err != nil {
		return ClassifiedResponse{}, err
	}
	if len(emails) == 0 {
		return ClassifiedResponse{}, ErrNoSuchReply
	}
	e := emails[0]
	e.BrokerID, e.BrokerName, e.ManualMatch = brokerID, target, true
	profileID, err := store.ResolveProfileForReply(brokerID, append([]string{e.InReplyTo}, e.References...))
	if err != nil {
		profileID = history.DefaultProfileID
	}
	classified, _, err := RecordReplyForProfile(store, &e, profileID, false)
	if err != nil {
		return classified, err
	}
	// a later --reclassify cannot know a person vouched for it, so pin the verdict
	if classified.Type == ResponseSuccess || classified.Type == ResponseNoData {
		if r, err := store.FindBrokerResponseBySubject(profileID, brokerID, e.Subject, e.ReceivedAt); err == nil && r != nil {
			_ = store.MarkBrokerResponseReviewed(r.ID, profileID)
		}
	}
	if m.config.AutoArchive && e.UID > 0 {
		err := m.EnsureFolderExists(m.config.ArchiveFolder)
		if err == nil {
			err = m.ArchiveEmails([]uint32{e.UID}, m.config.ArchiveFolder)
		}
		if err != nil {
			log.Printf("Warning: could not archive the attached reply: %v", err)
		}
	}
	return classified, nil
}

// Snippet is the start of a mail's text on one line, n characters at most.
func Snippet(e Email, n int) string {
	body := strings.Join(strings.Fields(e.Body), " ")
	if r := []rune(body); len(r) > n {
		return string(r[:n]) + "…"
	}
	return body
}
