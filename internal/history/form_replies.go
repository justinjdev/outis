// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FormReplyWait is how long a company that was asked to handle a request by
// email may stay silent before its form is back on the person's list.
const FormReplyWait = 45 * 24 * time.Hour

const formReplyPrefix = "form-reply:"

// ClaimFormReply takes a company's one slot for the reply to "use our web
// form", before the mail goes out. It fails if the slot is taken. A crash
// leaves the slot taken, so a reply that may have gone out is never repeated.
func (s *Store) ClaimFormReply(profileID, brokerID string) error {
	key := formReplyPrefix + brokerID
	return s.ClaimAutomationAction(profileID, key, key)
}

// ReleaseFormReply frees the slot of a reply that certainly did not go out.
func (s *Store) ReleaseFormReply(profileID, brokerID string) error {
	return s.RetryAutomationAction(profileID, formReplyPrefix+brokerID)
}

// FinishFormReply records which answer the reply was for. sent is false when
// the company's mail server refused it; the slot stays taken either way.
func (s *Store) FinishFormReply(profileID, brokerID string, responseID int64, sent bool) error {
	state := "progress"
	if sent {
		state = "submitted"
	}
	return s.FinishAutomationAction(profileID, formReplyPrefix+brokerID, state, strconv.FormatInt(responseID, 10))
}

// FormReplied lists the companies whose slot is taken, whatever came of it.
func (s *Store) FormReplied(profileID string) (map[string]bool, error) {
	replies, err := s.formReplies(profileID)
	out := make(map[string]bool, len(replies))
	for id := range replies {
		out[id] = true
	}
	return out, err
}

type formReply struct {
	state  string
	answer int64
	at     time.Time
}

func (s *Store) formReplies(profileID string) (map[string]formReply, error) {
	rows, err := s.query(`SELECT action_key, state, note, updated_at FROM automation_attempts
		WHERE profile_id = ? AND subject LIKE ?`, normalizeProfileID(profileID), formReplyPrefix+"%")
	if err != nil {
		return nil, fmt.Errorf("failed to read form replies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]formReply{}
	for rows.Next() {
		var key, note string
		var r formReply
		if err := rows.Scan(&key, &r.state, &note, &r.at); err != nil {
			return nil, fmt.Errorf("failed to read form replies: %w", err)
		}
		r.answer, _ = strconv.ParseInt(note, 10, 64)
		out[strings.TrimPrefix(key, formReplyPrefix)] = r
	}
	return out, rows.Err()
}

// FormRepliesWaiting lists the companies that were asked to handle the request
// by email and have not insisted on their form since, with when they were asked.
func (s *Store) FormRepliesWaiting(profileID string, now time.Time) (map[string]time.Time, error) {
	replies, err := s.formReplies(profileID)
	if err != nil || len(replies) == 0 {
		return nil, err
	}
	answers, err := s.GetBrokerResponses(profileID, "form_required", false, -1)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for id, r := range replies {
		if r.state == "submitted" && now.Sub(r.at) < FormReplyWait {
			out[id] = r.at
		}
	}
	for _, a := range answers {
		at, ok := out[a.BrokerID]
		// a minute of slack: the mail server's clock dates the answer
		if ok && a.ID > replies[a.BrokerID].answer && a.ReceivedAt.After(at.Add(-time.Minute)) {
			delete(out, a.BrokerID)
		}
	}
	return out, nil
}

func (s *Store) countFormRepliesSince(profileID string, since time.Time) (int, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM automation_attempts WHERE profile_id = ? AND subject LIKE ?
		AND state IN ('submitted', 'unknown') AND updated_at >= ?`, normalizeProfileID(profileID), formReplyPrefix+"%", since).Scan(&n)
	return n, err
}
