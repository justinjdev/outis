// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/template"
)

// BrokerKind is the brokers of one category.
type BrokerKind struct {
	Name    string
	Brokers []BrokerWithStatus
}

// EveryoneView is about the brokers that are too many to read one letter each:
// one approval, then the cycles do the rest.
type EveryoneView struct {
	Total, Written, Left int
	Kinds                []BrokerKind
	Sample               Letter
	Fields               []string
	Limit, Days          int
	Token                string // identifies every letter there is to send, for the approval
	On, Automatic        bool
	Next                 time.Time // zero when a run is due now
}

// Everyone is nil when the list has no such broker.
func (e *Env) Everyone(p config.NamedProfile) (*EveryoneView, error) {
	if e.Cfg == nil {
		return nil, Refusal{Blocked, "Finish setup first."}
	}
	rows, err := e.EveryoneRows(p.ID)
	if err != nil {
		return nil, unreadable(err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	installed := e.OS.Installed()
	v := &EveryoneView{Total: len(rows), Limit: e.Cfg.AutoDailyLimit(), On: e.Cfg.Schedule.SendsFor(p.ID), Automatic: e.Cfg.Schedule.Enabled || installed}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q", p.ID, e.Cfg.EmailForProfile(p).From)
	kinds := map[string][]BrokerWithStatus{}
	for _, b := range rows {
		kinds[b.Category] = append(kinds[b.Category], b)
		if Written(b) {
			v.Written++
			continue
		}
		msg, err := e.LetterFor(p, b.Broker).Render(e.Engine, p.Profile, b.Broker)
		if err != nil {
			return nil, fmt.Errorf("letter to %s: %w", b.Name, err)
		}
		_, _ = fmt.Fprintf(h, " %q %q %q %q", b.ID, b.Email, msg.Subject, msg.Body)
		if v.Left++; v.Left == 1 {
			v.Sample = Letter{BrokerWithStatus: b, Subject: msg.Subject, Body: msg.Body}
			v.Fields = template.LetterFields(p.Profile, e.Cfg.RequestTemplate(p.Profile), e.Engine.DetailsFor(p.Profile, b.Broker))
		}
	}
	v.Token = hex.EncodeToString(h.Sum(nil))
	v.Days = (v.Left + v.Limit - 1) / v.Limit
	for id, brokers := range kinds {
		name := BrokerKinds[id]
		if name == "" {
			name = id
		}
		slices.SortFunc(brokers, func(a, b BrokerWithStatus) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		v.Kinds = append(v.Kinds, BrokerKind{Name: name, Brokers: brokers})
	}
	slices.SortFunc(v.Kinds, func(a, b BrokerKind) int {
		return cmp.Or(cmp.Compare(len(b.Brokers), len(a.Brokers)), strings.Compare(a.Name, b.Name))
	})
	if installed {
		v.Next = schedule.NextOSRunEvery(time.Now(), e.Cfg.Schedule.IntervalHours)
	} else if st, err := schedule.LoadState(e.DataDir); err == nil && st != nil {
		if next := st.LastRun.Add(schedule.IntervalFor(e.Cfg.Schedule.IntervalHours)); next.After(time.Now()) {
			v.Next = next
		}
	}
	return v, nil
}

// SetEveryone starts or stops writing to every other broker for p. A start
// counts only for the letters token stands for, see EveryoneView.
func (e *Env) SetEveryone(p config.NamedProfile, on bool, token string) error {
	return e.Update(func(c *config.Config) error {
		if !c.HasProfile() {
			return Refusal{Blocked, "Finish setup first."}
		}
		if on {
			if err := e.checkEveryone(c, p.ID, token); err != nil {
				return err
			}
		}
		c.Schedule.AllBrokers = slices.DeleteFunc(slices.Clone(c.Schedule.AllBrokers), func(id string) bool { return id == p.ID })
		if !on {
			c.Schedule.SendRequests = false
			return nil
		}
		c.Schedule.AllBrokers = append(c.Schedule.AllBrokers, p.ID)
		c.Schedule.Enabled = true
		// who approves this was told what "Before your first send" says
		if id := SendGateID(p.ID); !slices.Contains(c.Options.NoticesSeen, id) {
			c.Options.NoticesSeen = append(slices.Clone(c.Options.NoticesSeen), id)
		}
		return nil
	})
}

// checkEveryone refuses a start unless the letters as c has them, which may be
// newer than e, are the ones token stands for.
func (e *Env) checkEveryone(c *config.Config, profileID, token string) error {
	p, err := c.GetProfile(profileID)
	if err != nil {
		return Refusal{Invalid, err.Error()}
	}
	if LettersBlock(c, p) != "" {
		return Refusal{Blocked, "Nothing was started, because Outis can’t send your letters yet."}
	}
	now := *e
	now.Cfg = c
	list, err := Relist(e.BrokerOverride, e.Cfg, c)
	if err != nil {
		return err
	}
	if list != nil {
		now.Brokers = list
	}
	if err := now.Engine.UseConfig(c); err != nil {
		return Refusal{Blocked, "Could not write the letters: " + err.Error()}
	}
	v, err := now.Everyone(p)
	var r Refusal
	if err != nil && !errors.As(err, &r) {
		return Refusal{Blocked, "Could not write the letters: " + err.Error()}
	}
	if err != nil {
		return err
	}
	if v == nil || v.Token != token {
		return Refusal{Changed, "Nothing was started. The letters changed since this page was opened. Check them again below."}
	}
	return nil
}
