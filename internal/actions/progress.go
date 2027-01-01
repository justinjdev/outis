// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// startTime is how long an approved send may take to try its first letter.
const startTime = 2 * time.Minute

// Progress is how the last approved send of letters stands. It comes from the
// history, so it holds after a restart and counts what any Outis sent.
type Progress struct {
	Running    bool // this process or another one is sending now
	SentDay    int  // emails from this mailbox in the last 24 hours
	DailyLimit int

	// The last send approved in the assistant. Approved is zero when there was
	// none lately, and then so are the rest.
	Approved    time.Time
	Total       int
	Sent        int
	Unconfirmed int // may have gone out, so not to be repeated unasked
	Failed      int
	Left        int  // not tried yet
	Batch       bool // the assistant sends these one by one, with send_email
	Starting    bool // approved a moment ago, and no letter tried yet
}

// Progress works out how p's last approved send stands.
func (e *Env) Progress(p config.NamedProfile) (Progress, error) {
	var out Progress
	if e.Cfg == nil || e.Store == nil {
		return out, nil
	}
	release, err := e.Hold(p.ID)
	if r, ok := errors.AsType[Refusal](err); ok && r.Kind == Busy {
		out.Running = true
	} else if err != nil {
		return out, err
	} else {
		release()
	}
	out.DailyLimit = EffectiveDailyLimit(e.Cfg)
	if out.SentDay, err = e.Store.CountSentSinceProfiles(e.Cfg.MailboxProfileIDs(p), time.Now().Add(-24*time.Hour)); err != nil {
		return out, err
	}
	last, err := e.Store.LastApprovedSend(p.ID)
	if err != nil || last == nil {
		return out, err
	}
	requests, err := e.Store.RequestsSince(p.ID, last.At)
	if err != nil {
		return out, err
	}

	// By company. A letter that went out, or may have, stays so whatever a later
	// try did.
	companies, byID := last.BrokerIDs, len(last.BrokerIDs) > 0
	if !byID {
		companies = last.Companies
	}
	weight := map[history.Status]int{history.StatusFailed: 1, history.StatusUnconfirmed: 2, history.StatusSent: 3}
	status := map[string]history.Status{}
	set := func(st history.Status, id, name string) {
		key := id
		if !byID {
			key = companyKey(name)
		}
		if weight[st] > weight[status[key]] {
			status[key] = st
		}
	}
	if !out.Running { // otherwise it is the letter being sent right now
		for id, at := range e.Store.UnrecordedSendsSince("broker", p.ID) {
			if b := e.Brokers.FindByID(id); b != nil && !at.Before(last.At) {
				set(history.StatusUnconfirmed, id, b.Name)
			}
		}
	}
	for _, r := range requests {
		if r.Template != history.MethodForm && r.SentMethod != history.MethodForm {
			set(r.Status, r.BrokerID, r.BrokerName)
		}
	}
	out.Approved, out.Total, out.Batch = last.At, max(last.Count, len(companies)), last.Kind == "batch"
	for _, c := range companies {
		if !byID {
			c = companyKey(c)
		}
		switch status[c] {
		case history.StatusSent:
			out.Sent++
		case history.StatusUnconfirmed:
			out.Unconfirmed++
		case history.StatusFailed:
			out.Failed++
		}
	}
	out.Left = out.Total - out.Sent - out.Unconfirmed - out.Failed
	out.Starting = !out.Running && !out.Batch && out.Left == out.Total && time.Since(last.At) < startTime
	return out, nil
}

// companyKey matches a name as it was shown with the one in the history.
func companyKey(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }
