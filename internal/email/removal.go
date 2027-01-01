// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package email

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/template"
)

// ErrNotStarted means a letter was not handed to the mail server at all,
// because its start could not be noted or an earlier one may have gone out
// (history.ErrMayHaveGone).
var ErrNotStarted = errors.New("not sent")

// SendRemoval renders the removal request for b, sends it from `from`, and
// returns the history record for the attempt (sent, failed or unconfirmed) for
// the caller to store. A render failure or ErrNotStarted returns an error and
// no record: nothing was attempted. The start is noted in the history's journal
// first and ends when Store.Add stores the record, or here if the letter
// certainly did not go out.
func SendRemoval(ctx context.Context, s *SMTPSender, eng *template.Engine, letter Letter, np config.NamedProfile, from string, b broker.Broker) (*history.Record, error) {
	rendered, err := letter.Render(eng, np.Profile, b)
	if err != nil {
		return nil, fmt.Errorf("failed to render template: %w", err)
	}
	start := &history.Record{ProfileID: np.ID, BrokerID: b.ID, BrokerName: b.Name, Email: b.Email,
		Template: rendered.Template, SentAt: time.Now(), Details: eng.DetailsFor(np.Profile, b)}
	if letter.store != nil {
		if err := letter.store.StartSend(start); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotStarted, err)
		}
	}
	result := s.Send(ctx, Message{To: b.Email, From: from, Subject: rendered.Subject, Body: rendered.Body})

	record := &history.Record{
		ProfileID:  np.ID,
		BrokerID:   b.ID,
		BrokerName: b.Name,
		Email:      b.Email,
		Template:   rendered.Template,
		SentAt:     time.Now(),
		Status:     history.StatusSent,
		MessageID:  result.MessageID,
		Details:    eng.DetailsFor(np.Profile, b),
	}
	if !result.Success {
		record.Status = history.StatusFailed
		if result.Uncertain {
			record.Status = history.StatusUnconfirmed
		}
		if letter.store != nil && !result.Uncertain {
			if err := letter.store.EndSend(start); err != nil { // storing the failed row clears it too
				log.Printf("could not clear the started send to %s: %v", b.ID, err)
			}
		}
		record.Error = "unknown error"
		if result.Error != nil {
			record.Error = result.Error.Error()
		}
	}
	return record, nil
}
