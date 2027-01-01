// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/justinjdev/outis/internal/fsutil"
)

// Mail that went out but whose history row could not be written is kept in a
// small journal next to history.db, so a restart still knows not to send it
// again. The next NewStore that can write replays it into the database and
// removes the file. Reads and writes hold a cross-process lock.
//
// StartSend also notes each letter here before the mail server is called, so
// closing Outis in the middle of a send can't lose it.
const unrecordedFile = "unrecorded-sends.jsonl"

// startWait is how long a start with no end may still be a send under way in
// some process. After it, the letter counts as possibly sent.
const startWait = 10 * time.Minute

const interruptedText = "Outis was closed while sending this letter: check your Sent folder"

// ErrMayHaveGone means this letter is being sent right now or may have gone
// out already, so it must not be sent again.
var ErrMayHaveGone = errors.New("this letter may already have gone out; check your Sent folder")

type unrecordedEntry struct {
	Kind      string    `json:"kind"` // "broker" or "account"
	ProfileID string    `json:"profile"`
	TargetID  string    `json:"target"` // broker or platform id
	Name      string    `json:"name,omitempty"`
	To        string    `json:"to,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	Template  string    `json:"template,omitempty"`
	MessageID string    `json:"message_id,omitempty"`
	Minimal   bool      `json:"minimal,omitempty"` // written by versions before Details
	Details   Details   `json:"details,omitempty"`
	At        time.Time `json:"at"`
	// Start is the broker id of a letter that was started and has no known end.
	// On disk it stands in place of target: versions that don't know it drop a
	// line with no target, and would store any other as sent.
	Start string `json:"start,omitempty"`
}

func (e unrecordedEntry) line() ([]byte, error) {
	if e.Start != "" {
		e.TargetID = ""
	}
	line, err := json.Marshal(e)
	return append(line, '\n'), err
}

// underway reports whether a live process may still be sending this start. A
// time far in the future is a changed clock, not a send.
func (e unrecordedEntry) underway() bool { return time.Since(e.At).Abs() < startWait }

func (e unrecordedEntry) sameTarget(o unrecordedEntry) bool {
	return e.Kind == o.Kind && e.ProfileID == o.ProfileID && e.TargetID == o.TargetID
}

func brokerEntry(r *Record) unrecordedEntry {
	return unrecordedEntry{Kind: "broker", ProfileID: normalizeProfileID(r.ProfileID), TargetID: r.BrokerID,
		Name: r.BrokerName, To: r.Email, Template: r.Template, MessageID: r.MessageID, Details: r.Details, At: r.SentAt}
}

func (e unrecordedEntry) details() Details {
	if e.Minimal {
		return DetailsMinimal
	}
	return e.Details
}

func (s *Store) journalLock() (func(), error) {
	return fsutil.Lock(s.journalPath+".lock", 5*time.Second)
}

func (s *Store) appendUnrecorded(e unrecordedEntry) error {
	release, err := s.journalLock()
	if err != nil {
		return err
	}
	defer release()
	return s.appendLocked(e)
}

func (s *Store) appendLocked(e unrecordedEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	line, err := e.line()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.journalPath, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	// a torn last line (crash mid-write) would swallow this entry too: end it first
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], st.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// JournalUnrecordedSend notes a removal email that went out but could not be
// stored (see Store.Add), for UnrecordedSendSince and the next replay.
func (s *Store) JournalUnrecordedSend(r *Record) error {
	return s.appendUnrecorded(brokerEntry(r))
}

// StartSend notes a letter before the mail server is called. On an error it
// must not be sent: ErrMayHaveGone if an earlier one is under way or may have
// gone out, anything else if the note can't be written. Add ends it once the
// row is stored; one that never ends counts as sent and, after startWait,
// becomes an unconfirmed row.
func (s *Store) StartSend(r *Record) error {
	e := brokerEntry(r)
	e.Start = e.TargetID
	release, err := s.journalLock()
	if err != nil {
		return fmt.Errorf("could not note the letter before sending it: %w", err)
	}
	defer release()
	seen, _ := s.settleStarts()
	for _, o := range seen {
		if o.sameTarget(e) && time.Since(o.At) < ResendCooldown {
			return ErrMayHaveGone
		}
	}
	// the caller may have chosen this broker just before its row was stored
	interrupted, err := s.interruptedSend(e)
	if err != nil {
		return fmt.Errorf("could not check for an earlier letter: %w", err)
	}
	if interrupted {
		return ErrMayHaveGone
	}
	if err := s.appendLocked(e); err != nil {
		return fmt.Errorf("could not note the letter before sending it: %w", err)
	}
	return nil
}

// EndSend drops what StartSend noted: the row is stored, or the letter
// certainly did not go out.
func (s *Store) EndSend(r *Record) error {
	if _, err := os.Stat(s.journalPath); os.IsNotExist(err) {
		return nil
	}
	release, err := s.journalLock()
	if err != nil {
		return err
	}
	defer release()
	e := brokerEntry(r)
	all := s.readUnrecorded()
	var left []unrecordedEntry
	for _, o := range all {
		if o.Start == "" || !o.sameTarget(e) {
			left = append(left, o)
		}
	}
	if len(left) == len(all) {
		return nil
	}
	return s.rewriteJournal(left)
}

// settleStarts stores each start that is no longer under way as an
// unconfirmed row, and drops those whose outcome is known. It returns every
// entry that is or may be a letter sent without a row, the ones it just stored
// included since the caller may have read the database before, and what is left
// in the file. The caller holds the journal lock.
func (s *Store) settleStarts() (seen, left []unrecordedEntry) {
	all := s.readUnrecorded()
	for _, e := range all {
		if e.Start != "" {
			if journaledAsSent(all, e) || s.recorded(e) {
				continue
			}
			if !e.underway() && s.insert(&Record{ProfileID: e.ProfileID, BrokerID: e.TargetID, BrokerName: e.Name, Email: e.To,
				Template: e.Template, Status: StatusUnconfirmed, Error: interruptedText, SentAt: e.At, Details: e.details()}) == nil {
				seen = append(seen, e)
				continue
			}
		}
		seen, left = append(seen, e), append(left, e)
	}
	if len(left) != len(all) {
		_ = s.rewriteJournal(left) // recorded drops them next time if this fails
	}
	return seen, left
}

// journaledAsSent reports whether the send that e started was journaled since.
func journaledAsSent(all []unrecordedEntry, e unrecordedEntry) bool {
	for _, o := range all {
		if o.Start == "" && o.sameTarget(e) && !o.At.Before(e.At) {
			return true
		}
	}
	return false
}

// interruptedSend reports whether settleStarts stored a row for this target
// that nobody has corrected and no reply has answered.
func (s *Store) interruptedSend(e unrecordedEntry) (bool, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM removal_requests WHERE profile_id = ? AND broker_id = ? AND status = ? AND error = ?
		AND COALESCE(pipeline_status, '') IN ('', ?) AND sent_at >= ?`, e.ProfileID, e.TargetID, string(StatusUnconfirmed),
		interruptedText, string(PipelineEmailSent), time.Now().Add(-ResendCooldown)).Scan(&n)
	return n > 0, err
}

func (s *Store) rewriteJournal(entries []unrecordedEntry) error {
	if len(entries) == 0 {
		return os.Remove(s.journalPath)
	}
	var raw []byte
	for _, e := range entries {
		line, err := e.line()
		if err != nil {
			return err
		}
		raw = append(raw, line...)
	}
	return fsutil.WriteFileAtomic(s.journalPath, raw, 0o600)
}

// JournalUnrecordedAccount is JournalUnrecordedSend for an account-deletion email.
func (s *Store) JournalUnrecordedAccount(r *AccountRequest) error {
	return s.appendUnrecorded(unrecordedEntry{Kind: "account", ProfileID: normalizeProfileID(r.ProfileID), TargetID: r.PlatformID,
		To: r.To, Subject: r.Subject, MessageID: r.MessageID, At: r.SentAt})
}

func (s *Store) readUnrecorded() []unrecordedEntry {
	raw, err := os.ReadFile(s.journalPath)
	if err != nil {
		return nil
	}
	var out []unrecordedEntry
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e unrecordedEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Start != "" {
			e.TargetID = e.Start
		}
		if e.TargetID != "" { // a torn last line is dropped
			out = append(out, e)
		}
	}
	return out
}

// unrecordedSentSince counts journaled sends of the given profiles at or after
// since: they went out but are not in the database yet, so the daily cap
// must see them.
func (s *Store) unrecordedSentSince(profileIDs []string, since time.Time) int {
	release, err := s.journalLock()
	if err != nil {
		return 0
	}
	defer release()
	n := 0
	seen, _ := s.settleStarts()
	for _, e := range seen {
		if e.At.Before(since) {
			continue
		}
		for _, id := range profileIDs {
			if e.ProfileID == normalizeProfileID(id) {
				n++
				break
			}
		}
	}
	return n
}

// recorded reports whether the database already holds this entry: same
// profile and target, and the same message id (or send time without one). A
// start has neither: any email stored since then is its outcome.
func (s *Store) recorded(e unrecordedEntry) bool {
	table, col := "removal_requests", "broker_id"
	if e.Kind == "account" {
		table, col = "account_requests", "platform_id"
	}
	q := `SELECT COUNT(*) FROM ` + table + ` WHERE profile_id = ? AND ` + col + ` = ? AND `
	args := []any{e.ProfileID, e.TargetID}
	if e.Start != "" {
		q += `sent_method = 'smtp' AND sent_at >= ?`
		args = append(args, e.At)
	} else if e.MessageID != "" {
		q += `message_id = ?`
		args = append(args, e.MessageID)
	} else {
		q += `sent_at = ?`
		args = append(args, e.At)
	}
	var n int
	return s.queryRow(q, args...).Scan(&n) == nil && n > 0
}

// UnrecordedSendSince returns when the journal says this profile's mail of
// kind ("broker" or "account") to target went out, or may have, without a
// row within ResendCooldown.
func (s *Store) UnrecordedSendSince(kind, profileID, targetID string) (time.Time, bool) {
	release, err := s.journalLock()
	if err != nil {
		return time.Time{}, false
	}
	defer release()
	profileID = normalizeProfileID(profileID)
	seen, _ := s.settleStarts()
	for _, e := range seen {
		if e.Kind == kind && e.ProfileID == profileID && e.TargetID == targetID && time.Since(e.At) < ResendCooldown {
			return e.At, true
		}
	}
	return time.Time{}, false
}

// replayUnrecorded stores journaled sends and drops them from the file. What
// still fails stays for the next open, unless it is older than ResendCooldown
// (the journal only guards the cooldown, so it must not grow forever). Rows
// already in the database are skipped, so a crash between the inserts and the
// rewrite does not store everything twice.
func (s *Store) replayUnrecorded() {
	if _, err := os.Stat(s.journalPath); err != nil {
		return
	}
	release, err := s.journalLock()
	if err != nil {
		return
	}
	defer release()
	_, entries := s.settleStarts()
	var left []unrecordedEntry
	for _, e := range entries {
		if e.Start != "" {
			if time.Since(e.At) < ResendCooldown {
				left = append(left, e)
			}
			continue
		}
		if s.recorded(e) {
			continue
		}
		var err error
		switch e.Kind {
		case "account":
			err = s.AddAccountRequest(&AccountRequest{ProfileID: e.ProfileID, PlatformID: e.TargetID, To: e.To, Subject: e.Subject,
				MessageID: e.MessageID, Method: AccountMailSMTP, Status: "sent", SentAt: e.At})
		default:
			err = s.insert(&Record{ProfileID: e.ProfileID, BrokerID: e.TargetID, BrokerName: e.Name, Email: e.To, Template: e.Template,
				Status: StatusSent, MessageID: e.MessageID, SentAt: e.At, Details: e.details()})
		}
		if err != nil && time.Since(e.At) < ResendCooldown {
			left = append(left, e)
		}
	}
	if len(left) == 0 || len(left) != len(entries) { // a file of torn lines goes too
		_ = s.rewriteJournal(left)
	}
}
