// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
)

// HistoryUnreadable is why nothing is sent without the history.
const HistoryUnreadable = "Outis can’t read its history, so it won’t send anything."

// unreadable refuses because of a history error, and keeps it for the log.
func unreadable(err error) error { return errors.Join(Refusal{Blocked, HistoryUnreadable}, err) }

// Letter is the letter to one company. Subject and Body are set only when it
// can be written to now.
type Letter struct {
	BrokerWithStatus
	Subject, Body string
	// Held means the company answered and its reply is being handled, so the
	// whole letter must not go out again yet. Waiting is then set too.
	Held bool
	// Interrupted means Outis ended while it sent this letter, or could not
	// record it, so it may already have gone. Waiting is then set too.
	Interrupted bool
}

// LetterList is what the Letters page shows of the operators.
type LetterList struct {
	Ready, Others []Letter
	// Shown identifies exactly what Ready says and where it goes, so an approval
	// counts only for the text the person had in front of them.
	Shown string
}

// Letters are the letters to the operators, those to send now and the rest.
func (e *Env) Letters(p config.NamedProfile) (LetterList, error) {
	var l LetterList
	if e.Cfg == nil {
		return l, Refusal{Blocked, "Finish setup first."}
	}
	rows, err := e.OperatorRows(p.ID)
	if err != nil {
		return l, unreadable(err)
	}
	var held []string
	var started map[string]time.Time
	if e.Store != nil {
		started = e.Store.UnrecordedSendsSince("broker", p.ID)
		if held, err = aireply.Holding(e.Cfg, e.Store, p, time.Now()); err != nil {
			return l, unreadable(err)
		}
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q", p.ID, e.Cfg.EmailForProfile(p).From)
	for _, b := range rows {
		isHeld := slices.Contains(held, b.ID)
		interrupted := !started[b.ID].IsZero() || email.SentButUnrecorded(p.ID, b.ID)
		b.Waiting = b.Waiting || isHeld || interrupted
		if !CanWrite(b) {
			l.Others = append(l.Others, Letter{BrokerWithStatus: b, Held: isHeld, Interrupted: interrupted})
			continue
		}
		msg, err := e.LetterFor(p, b.Broker).Render(e.Engine, p.Profile, b.Broker)
		if err != nil {
			return LetterList{}, fmt.Errorf("letter to %s: %w", b.Name, err)
		}
		_, _ = fmt.Fprintf(h, " %q %q %q %q", b.ID, b.Email, msg.Subject, msg.Body)
		l.Ready = append(l.Ready, Letter{BrokerWithStatus: b, Subject: msg.Subject, Body: msg.Body})
	}
	l.Shown = hex.EncodeToString(h.Sum(nil))
	return l, nil
}
