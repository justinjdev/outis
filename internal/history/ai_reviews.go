// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// What became of a reply that Claude read.
const (
	AIRetry   = "retry"   // no usable answer yet: ask again at the next check
	AIQueued  = "queued"  // a letter is decided but not sent yet
	AIWaiting = "waiting" // on the person's list
	AISent    = "sent"    // a letter or the person's draft went out
	AIDone    = "done"    // recorded, nothing more to do
	AILeft    = "left"    // the person left it unanswered
)

// AIReview is what Claude made of one reply, and what Outis did about it.
type AIReview struct {
	ResponseID int64
	ProfileID  string
	BrokerID   string
	BrokerName string
	RequestID  int64 // the request the reply answers, 0 when unknown
	Action     string
	Summary    string
	Quote      string // the sentence it relied on
	Deadline   string // a date the company gave, as YYYY-MM-DD
	Asked      []string
	Extension  bool   // the company claimed the extra time the law allows
	Draft      string // with the person's details filled in
	Reason     string // why it needs the person
	Letter     string // which fixed letter, if one
	Sent       string // the text that went out
	State      string
	Tries      int
	Notified   bool // the daily email covered it

	InputTokens, OutputTokens int64
	Cost                      float64 // US dollars

	CreatedAt, UpdatedAt time.Time
}

func (s *Store) migrateAIReviews() error {
	_, err := s.exec(`CREATE TABLE IF NOT EXISTS ai_reviews (
		response_id INTEGER PRIMARY KEY, profile_id TEXT NOT NULL, broker_id TEXT NOT NULL, broker_name TEXT NOT NULL,
		request_id INTEGER NOT NULL DEFAULT 0, action TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '',
		quote TEXT NOT NULL DEFAULT '', deadline TEXT NOT NULL DEFAULT '', asked TEXT NOT NULL DEFAULT '',
		extension INTEGER NOT NULL DEFAULT 0, draft TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
		letter TEXT NOT NULL DEFAULT '', sent TEXT NOT NULL DEFAULT '', state TEXT NOT NULL, tries INTEGER NOT NULL DEFAULT 0,
		notified INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
		cost REAL NOT NULL DEFAULT 0, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_ai_reviews_state ON ai_reviews(profile_id, state);`)
	return err
}

const aiReviewCols = `response_id, profile_id, broker_id, broker_name, request_id, action, summary, quote, deadline, asked, extension,
	draft, reason, letter, sent, state, tries, notified, input_tokens, output_tokens, cost, created_at, updated_at`

// SaveAIReview stores r, replacing what was known about the same reply.
func (s *Store) SaveAIReview(r *AIReview) error {
	r.ProfileID, r.UpdatedAt = normalizeProfileID(r.ProfileID), time.Now()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = r.UpdatedAt
	}
	_, err := s.exec(`INSERT OR REPLACE INTO ai_reviews (`+aiReviewCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ResponseID, r.ProfileID, r.BrokerID, r.BrokerName, r.RequestID, r.Action, r.Summary, r.Quote, r.Deadline, strings.Join(r.Asked, ","), boolInt(r.Extension),
		r.Draft, r.Reason, r.Letter, r.Sent, r.State, r.Tries, boolInt(r.Notified), r.InputTokens, r.OutputTokens, r.Cost, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to save the decision about a reply: %w", err)
	}
	return nil
}

func scanAIReview(row scanner) (*AIReview, error) {
	var r AIReview
	var asked string
	var extension, notified int
	var created, updated sql.NullString
	if err := row.Scan(&r.ResponseID, &r.ProfileID, &r.BrokerID, &r.BrokerName, &r.RequestID, &r.Action, &r.Summary, &r.Quote, &r.Deadline, &asked, &extension,
		&r.Draft, &r.Reason, &r.Letter, &r.Sent, &r.State, &r.Tries, &notified, &r.InputTokens, &r.OutputTokens, &r.Cost, &created, &updated); err != nil {
		return nil, err
	}
	if asked != "" {
		r.Asked = strings.Split(asked, ",")
	}
	r.Extension, r.Notified = extension == 1, notified == 1
	r.CreatedAt, r.UpdatedAt = parseFlexibleTimeString(created), parseFlexibleTimeString(updated)
	return &r, nil
}

// AIReview returns the decision about a reply, or nil when there is none for
// this profile.
func (s *Store) AIReview(responseID int64, profileID string) (*AIReview, error) {
	r, err := scanAIReview(s.queryRow(`SELECT `+aiReviewCols+` FROM ai_reviews WHERE response_id = ? AND profile_id = ?`, responseID, normalizeProfileID(profileID)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// AIReviews lists a profile's decisions, newest first, all of them or those in
// one state.
func (s *Store) AIReviews(profileID, state string, limit int) ([]AIReview, error) {
	where, args := "profile_id = ?", []any{normalizeProfileID(profileID)}
	if state != "" {
		where += " AND state = ?"
		args = append(args, state)
	}
	rows, err := s.query(`SELECT `+aiReviewCols+` FROM ai_reviews WHERE `+where+` ORDER BY created_at DESC, response_id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("failed to read the decisions about replies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AIReview
	for rows.Next() {
		r, err := scanAIReview(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to read the decisions about replies: %w", err)
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// AISpentSince adds up what reading replies cost, for every profile: they share
// one key.
func (s *Store) AISpentSince(since time.Time) (float64, error) {
	var sum float64
	err := s.queryRow(`SELECT COALESCE(SUM(cost), 0) FROM ai_reviews WHERE created_at >= ?`, since).Scan(&sum)
	return sum, err
}

// CloseAIReviews takes a company's open items off the list, all but one, once
// they no longer matter.
func (s *Store) CloseAIReviews(profileID, brokerID string, except int64) error {
	_, err := s.exec(`UPDATE ai_reviews SET state = ?, updated_at = ? WHERE profile_id = ? AND broker_id = ? AND response_id != ? AND state IN (?, ?)`,
		AIDone, time.Now(), normalizeProfileID(profileID), brokerID, except, AIWaiting, AIQueued)
	return err
}

// settleAIReview takes a reply the person sorted by hand off their list.
func (s *Store) settleAIReview(responseID int64, profileID string) error {
	_, err := s.exec(`UPDATE ai_reviews SET state = ?, reason = 'You sorted it yourself.', updated_at = ? WHERE response_id = ? AND profile_id = ? AND state IN (?, ?, ?)`,
		AIDone, time.Now(), responseID, normalizeProfileID(profileID), AIWaiting, AIQueued, AIRetry)
	return err
}

// MarkAIReviewsNotified records that the daily email covered what is waiting.
func (s *Store) MarkAIReviewsNotified(profileID string) error {
	_, err := s.exec(`UPDATE ai_reviews SET notified = 1 WHERE profile_id = ? AND state = ?`, normalizeProfileID(profileID), AIWaiting)
	return err
}

const aiReplyPrefix = "ai-reply:"

func aiReplyKey(brokerID, slot string) string { return aiReplyPrefix + brokerID + ":" + slot }

// ClaimAIReply takes a company's slot for one letter before it goes out, like
// ClaimFormReply: a crash leaves it taken.
func (s *Store) ClaimAIReply(profileID, brokerID, slot string) error {
	key := aiReplyKey(brokerID, slot)
	return s.ClaimAutomationAction(profileID, key, key)
}

// ReleaseAIReply frees the slot of a letter that certainly did not go out.
func (s *Store) ReleaseAIReply(profileID, brokerID, slot string) error {
	return s.RetryAutomationAction(profileID, aiReplyKey(brokerID, slot))
}

// FinishAIReply settles a slot. sent is false when the company's mail server
// refused the letter; the slot stays taken either way.
func (s *Store) FinishAIReply(profileID, brokerID, slot string, sent bool) error {
	state := "progress"
	if sent {
		state = "submitted"
	}
	return s.FinishAutomationAction(profileID, aiReplyKey(brokerID, slot), state, "")
}

// AIReplies lists the slots taken, by company.
func (s *Store) AIReplies(profileID string) (map[string][]string, error) {
	rows, err := s.query(`SELECT action_key FROM automation_attempts WHERE profile_id = ? AND subject LIKE ? ORDER BY updated_at`, normalizeProfileID(profileID), aiReplyPrefix+"%")
	if err != nil {
		return nil, fmt.Errorf("failed to read the letters sent: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		broker, slot, _ := strings.Cut(strings.TrimPrefix(key, aiReplyPrefix), ":")
		out[broker] = append(out[broker], slot)
	}
	return out, rows.Err()
}

func (s *Store) countAIRepliesSince(profileID string, since time.Time) (int, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM automation_attempts WHERE profile_id = ? AND subject LIKE ?
		AND state IN ('submitted', 'unknown') AND updated_at >= ?`, normalizeProfileID(profileID), aiReplyPrefix+"%", since).Scan(&n)
	return n, err
}
