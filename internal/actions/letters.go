// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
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
	// Interrupted means Outis ended while it sent this letter, could not record
	// it, or got no final answer from the mail server, so it may already have
	// gone. Waiting is then set too.
	Interrupted bool
	// Sending means the letter is on its way right now. Waiting is then set too.
	Sending bool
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
	begun := e.begun(p.ID)
	rows, err := e.OperatorRows(p.ID)
	if err != nil {
		return l, unreadable(err)
	}
	var held []string
	if e.Store != nil {
		if held, err = aireply.Holding(e.Cfg, e.Store, p, time.Now()); err != nil {
			return l, unreadable(err)
		}
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q", p.ID, e.Cfg.EmailForProfile(p).From)
	for _, b := range rows {
		isHeld := slices.Contains(held, b.ID)
		interrupted, sending := begun(b.ID)
		interrupted = interrupted || mayHaveGone(b)
		b.Waiting = b.Waiting || isHeld || interrupted || sending
		if !CanWrite(b) {
			l.Others = append(l.Others, Letter{BrokerWithStatus: b, Held: isHeld, Interrupted: interrupted, Sending: sending})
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

// mayHaveGone reports a last letter that nobody knows the end of. Any answer
// shows that it arrived.
func mayHaveGone(b BrokerWithStatus) bool {
	return b.Waiting && b.Status == string(history.StatusUnconfirmed) &&
		slices.Contains([]history.PipelineStatus{"", history.PipelineEmailSent, history.PipelineUnconfirmed}, b.Stage)
}

// begun finds the companies whose letter was started and not recorded: each is
// either interrupted or being sent now. Call it before reading who was written
// to, or a letter recorded in between would look as if it never went. Whether a
// send is under way, here or in another process, shows only by taking the mail
// lock for a moment, so that is done just for a letter young enough to be in
// hand.
func (e *Env) begun(profileID string) func(brokerID string) (interrupted, sending bool) {
	var started map[string]time.Time
	young := func(at time.Time) bool { return time.Since(at) < 2*sendTimeout }
	underWay := false
	if e.Store != nil {
		started = e.Store.UnrecordedSendsSince("broker", profileID)
		if slices.ContainsFunc(slices.Collect(maps.Values(started)), young) {
			release, free, err := schedule.TryLock(e.DataDir)
			if free {
				release()
				started = e.Store.UnrecordedSendsSince("broker", profileID) // the send may just have ended
			}
			underWay = err == nil && !free
		}
	}
	return func(id string) (interrupted, sending bool) {
		at, open := started[id]
		sending = open && underWay && young(at)
		return !sending && open || email.SentButUnrecorded(profileID, id), sending
	}
}
