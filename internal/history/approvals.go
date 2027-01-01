// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

// BatchApproval is an MCP batch preview waiting for a person. It's stored so the
// approver sees what the digest covers.
type BatchApproval struct {
	PlanID    string
	ProfileID string
	Digest    string
	Preview   string
	ExpiresAt time.Time
}

// ErrNoPendingApproval: unknown, expired, already approved or already spent.
var ErrNoPendingApproval = errors.New("no pending approval for this batch")

func (s *Store) migrateApprovals() error {
	_, err := s.exec(`CREATE TABLE IF NOT EXISTS batch_approvals (
		plan_id TEXT PRIMARY KEY, profile_id TEXT NOT NULL, digest TEXT NOT NULL,
		preview TEXT NOT NULL, created_at DATETIME NOT NULL, expires_at DATETIME NOT NULL,
		approved_at DATETIME, approved_by TEXT NOT NULL DEFAULT '', consumed_at DATETIME
	)`)
	return err
}

func (s *Store) CreateBatchApproval(a BatchApproval) error {
	// expired approvals are dead rows; drop them as new ones arrive
	if _, err := s.exec(`DELETE FROM batch_approvals WHERE expires_at < ?`, time.Now().Add(-24*time.Hour)); err != nil {
		return err
	}
	s.forgetEnded()
	_, err := s.exec(`INSERT INTO batch_approvals (plan_id, profile_id, digest, preview, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, a.PlanID, normalizeProfileID(a.ProfileID), a.Digest, a.Preview, time.Now().UTC(), a.ExpiresAt.UTC())
	return err
}

// ApproveBatch is the Automation page's side: pending and unexpired only, once.
func (s *Store) ApproveBatch(planID, approver string) error {
	r, err := s.exec(`UPDATE batch_approvals SET approved_at = ?, approved_by = ?
		WHERE plan_id = ? AND approved_at IS NULL AND consumed_at IS NULL AND expires_at > ?`,
		time.Now().UTC(), approver, planID, time.Now().UTC())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoPendingApproval
	}
	return nil
}

// ConsumeBatchApproval spends an approval for the exact digest, and only for
// the profile that asked for it. Atomic: one approval, one batch. ApproveBatch
// is not profile-scoped: the person approving sees every profile's batches.
func (s *Store) ConsumeBatchApproval(profileID, planID, digest string) error {
	r, err := s.exec(`UPDATE batch_approvals SET consumed_at = ?
		WHERE profile_id = ? AND plan_id = ? AND digest = ? AND approved_at IS NOT NULL AND consumed_at IS NULL AND expires_at > ?`,
		time.Now().UTC(), normalizeProfileID(profileID), planID, digest, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("consume batch approval: %w", err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoPendingApproval
	}
	s.forgetEnded()
	return nil
}

// ApprovedFor finds an approval that is given, unspent and unexpired for this
// profile and exact digest. ErrNoPendingApproval when there is none.
func (s *Store) ApprovedFor(profileID, digest string) (planID string, err error) {
	err = s.queryRow(`SELECT plan_id FROM batch_approvals
		WHERE profile_id = ? AND digest = ? AND approved_at IS NOT NULL AND consumed_at IS NULL AND expires_at > ?
		ORDER BY approved_at LIMIT 1`, normalizeProfileID(profileID), digest, time.Now().UTC()).Scan(&planID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoPendingApproval
	}
	return planID, err
}

// DeclineBatch ends a request, also one that was approved but not used yet:
// the last answer is the no. A row spent without an approval is a declined
// one, so an approval that came before is taken off it.
func (s *Store) DeclineBatch(planID string) error {
	now := time.Now().UTC()
	r, err := s.exec(`UPDATE batch_approvals SET consumed_at = ?, approved_at = NULL, approved_by = ''
		WHERE plan_id = ? AND consumed_at IS NULL AND expires_at > ?`, now, planID, now)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoPendingApproval
	}
	s.forgetEnded()
	return nil
}

// takenBack stands in approved_by of a request that a stop ended.
const takenBack = "stopped"

// TakeBackOpen ends every request of one kind (AskKinds) the profile has open,
// approved ones that were not used included: what they ask for was stopped, by
// the person or by an assistant for them. That is no answer, so the same may be
// asked again at once.
func (s *Store) TakeBackOpen(profileID, kind string) error {
	now := time.Now().UTC()
	_, err := s.exec(`UPDATE batch_approvals SET consumed_at = ?, approved_at = NULL, approved_by = '`+takenBack+`'
		WHERE profile_id = ? AND consumed_at IS NULL AND expires_at > ?
		AND CASE WHEN json_valid(preview) THEN json_extract(preview, '$.ask.kind') END = ?`, now, normalizeProfileID(profileID), now, kind)
	s.forgetEnded()
	return err
}

// WithdrawApproval takes a request away that nobody answered.
func (s *Store) WithdrawApproval(planID string) error {
	now := time.Now().UTC()
	_, err := s.exec(`UPDATE batch_approvals SET expires_at = ? WHERE plan_id = ? AND approved_at IS NULL AND consumed_at IS NULL AND expires_at > ?`, now, planID, now)
	s.forgetEnded()
	return err
}

// forgetEnded empties the questions that are over, which can quote a birth
// date or a reply. ApprovedSend still needs the letters that were sent, and of a
// batch that was begun which companies it writes to. The answer itself is
// already stored, so a failure here is only logged.
func (s *Store) forgetEnded() {
	if _, err := s.exec(`UPDATE batch_approvals SET preview = json_object('used', json('true'), 'ask', json_object('kind', 'batch'), 'emails',
			json((SELECT json_group_array(json_object('broker_id', json_extract(value, '$.broker_id'))) FROM json_each(preview, '$.emails'))))
		WHERE approved_at IS NOT NULL AND consumed_at IS NOT NULL
		AND CASE WHEN json_valid(preview) THEN json_extract(preview, '$.ask.kind') = 'batch' AND json_type(preview, '$.used') IS NULL AND json_array_length(preview, '$.emails') > 0 END`); err != nil {
		log.Printf("Warning: could not shorten answered questions in the history: %v", err)
	}
	if _, err := s.exec(`UPDATE batch_approvals SET preview = '{}'
		WHERE preview != '{}' AND (consumed_at IS NOT NULL OR expires_at <= ?)
		AND CASE WHEN json_valid(preview) THEN IFNULL(json_extract(preview, '$.ask.kind'), '') ELSE '' END != 'letters'
		AND CASE WHEN json_valid(preview) THEN json_type(preview, '$.used') END IS NULL`, time.Now().UTC()); err != nil {
		log.Printf("Warning: could not clear answered questions from the history: %v", err)
	}
}

// DeclinedSince reports whether the person said no to this exact digest after t.
func (s *Store) DeclinedSince(profileID, digest string, t time.Time) (bool, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM batch_approvals
		WHERE profile_id = ? AND digest = ? AND approved_at IS NULL AND consumed_at > ? AND approved_by <> '`+takenBack+`'`, normalizeProfileID(profileID), digest, t.UTC()).Scan(&n)
	return n > 0, err
}

func (s *Store) PendingBatchApprovals() ([]BatchApproval, error) {
	rows, err := s.query(`SELECT plan_id, profile_id, digest, preview, expires_at FROM batch_approvals
		WHERE approved_at IS NULL AND consumed_at IS NULL AND expires_at > ? ORDER BY created_at`, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []BatchApproval
	for rows.Next() {
		var a BatchApproval
		if err := rows.Scan(&a.PlanID, &a.ProfileID, &a.Digest, &a.Preview, &a.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
