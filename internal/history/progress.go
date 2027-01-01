// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

import (
	"encoding/json"
	"fmt"
	"time"
)

// ApprovedSend is a send of letters the person said yes to in the assistant.
type ApprovedSend struct {
	Kind      string    // "letters", sent in one go, or "batch", sent one by one
	At        time.Time // when the yes was used
	Count     int       // of letters; a batch's forms don't count
	BrokerIDs []string  // empty when the approval holds none
	Companies []string  // as the person was shown them
}

// LastApprovedSend is the profile's newest one, or nil. Approvals are kept for
// about a day.
func (s *Store) LastApprovedSend(profileID string) (*ApprovedSend, error) {
	rows, err := s.query(`SELECT preview, consumed_at FROM batch_approvals
		WHERE profile_id = ? AND approved_at IS NOT NULL AND consumed_at IS NOT NULL ORDER BY consumed_at DESC, rowid DESC`, normalizeProfileID(profileID))
	if err != nil {
		return nil, fmt.Errorf("failed to query approved sends: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var preview string
		var at time.Time
		if err := rows.Scan(&preview, &at); err != nil {
			return nil, fmt.Errorf("failed to scan approved send: %w", err)
		}
		var p struct {
			Ask struct {
				Kind      string   `json:"kind"`
				Count     int      `json:"count"`
				Companies []string `json:"companies"`
			} `json:"ask"`
			Emails []struct {
				BrokerID string `json:"broker_id"`
			} `json:"emails"`
		}
		if json.Unmarshal([]byte(preview), &p) != nil || p.Ask.Kind != "letters" && (p.Ask.Kind != "batch" || len(p.Emails) == 0) {
			continue
		}
		out := &ApprovedSend{Kind: p.Ask.Kind, At: localTime(at), Count: p.Ask.Count, Companies: p.Ask.Companies}
		for _, m := range p.Emails {
			if m.BrokerID != "" {
				out.BrokerIDs = append(out.BrokerIDs, m.BrokerID)
			}
		}
		if p.Ask.Kind == "batch" {
			out.Count = len(p.Emails)
		}
		return out, nil
	}
	return nil, rows.Err()
}

// RequestsSince returns the profile's requests made at or after since, oldest first.
func (s *Store) RequestsSince(profileID string, since time.Time) ([]Record, error) {
	return s.queryFullRecords(`SELECT `+requestCols+` FROM removal_requests WHERE profile_id = ? AND sent_at >= ? ORDER BY sent_at ASC, id ASC`,
		normalizeProfileID(profileID), since.UTC())
}
