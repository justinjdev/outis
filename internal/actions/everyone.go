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

// SharedLetter is a letter that several companies get, the same apart from
// their name and address: as it goes to the first of them.
type SharedLetter struct {
	Letter
	Brokers []BrokerWithStatus
}

// EveryoneView is about the brokers that are too many to read one letter each:
// one approval, then the cycles do the rest.
type EveryoneView struct {
	Total, Written, Left int
	MayHaveGone          []string // names of those not in Left whose letter may or may not have gone
	Kinds                []BrokerKind
	Sample               Letter         // the first of Letters
	Letters              []SharedLetter // every different one, the most common first
	Fields               []string
	Limit, Days          int
	Token                string // identifies every letter there is to send and Also, for the approval
	On, Automatic        bool
	Next                 time.Time // zero when a run is due now
	Also                 CycleWork // all that a start sets going, for every profile; zero if the runs are on already
}

// Everyone is nil when the list has no such broker.
func (e *Env) Everyone(p config.NamedProfile) (*EveryoneView, error) {
	if e.Cfg == nil {
		return nil, Refusal{Blocked, "Finish setup first."}
	}
	begun := e.begun(p.ID)
	rows, err := e.EveryoneRows(p.ID)
	if err != nil {
		return nil, unreadable(err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	installed := e.OS.Installed()
	v := &EveryoneView{Total: len(rows), Limit: e.Cfg.AutoDailyLimit(), On: e.Cfg.Schedule.SendsFor(p.ID), Automatic: e.Cfg.Schedule.Enabled || installed}
	v.Also = e.alsoStarts(e.Cfg, p.ID)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q %+v", p.ID, e.Cfg.EmailForProfile(p).From, v.Also)
	kinds, kindOf := map[string][]BrokerWithStatus{}, map[[2]string]int{}
	for _, b := range rows {
		kinds[b.Category] = append(kinds[b.Category], b)
		if Written(b) {
			v.Written++
			if mayHaveGone(b) {
				v.MayHaveGone = append(v.MayHaveGone, b.Name)
			}
			continue
		}
		if interrupted, sending := begun(b.ID); interrupted || sending {
			if interrupted {
				v.MayHaveGone = append(v.MayHaveGone, b.Name)
			}
			continue
		}
		msg, err := e.LetterFor(p, b.Broker).Render(e.Engine, p.Profile, b.Broker)
		if err != nil {
			return nil, fmt.Errorf("letter to %s: %w", b.Name, err)
		}
		_, _ = fmt.Fprintf(h, " %q %q %q %q", b.ID, b.Email, msg.Subject, msg.Body)
		v.Left++
		same := b.Broker
		same.Name, same.Email = "Company", ""
		common, err := e.LetterFor(p, b.Broker).Render(e.Engine, p.Profile, same)
		if err != nil {
			return nil, fmt.Errorf("letter to %s: %w", b.Name, err)
		}
		key := [2]string{common.Subject, common.Body}
		i, ok := kindOf[key]
		if !ok {
			i = len(v.Letters)
			kindOf[key] = i
			v.Letters = append(v.Letters, SharedLetter{Letter: Letter{BrokerWithStatus: b, Subject: msg.Subject, Body: msg.Body}})
			for _, f := range template.LetterFields(p.Profile, msg.Template, e.Engine.DetailsFor(p.Profile, b.Broker)) {
				if !slices.Contains(v.Fields, f) {
					v.Fields = append(v.Fields, f)
				}
			}
		}
		v.Letters[i].Brokers = append(v.Letters[i].Brokers, b)
	}
	slices.SortStableFunc(v.Letters, func(a, b SharedLetter) int { return cmp.Compare(len(b.Brokers), len(a.Brokers)) })
	if v.Left > 0 {
		v.Sample = v.Letters[0].Letter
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
// counts only for the letters token stands for, see EveryoneView. A stop also
// takes back approvals to start that were not used yet.
func (e *Env) SetEveryone(p config.NamedProfile, on bool, token string) error {
	err := e.Update(func(c *config.Config) error {
		if !c.HasProfile() {
			return Refusal{Blocked, "Finish setup first."}
		}
		if !on {
			StopEveryone(c, p.ID)
			return nil
		}
		if err := e.checkEveryone(c, p.ID, token); err != nil {
			return err
		}
		*c = *WithEveryone(c, p.ID)
		// who approves this was told what "Before your first send" says
		if id := SendGateID(p.ID); !slices.Contains(c.Options.NoticesSeen, id) {
			c.Options.NoticesSeen = append(slices.Clone(c.Options.NoticesSeen), id)
		}
		return nil
	})
	if err != nil || on || e.Store == nil {
		return err
	}
	return e.Store.TakeBackOpen(p.ID, "everyone")
}

// StopEveryone ends what WithEveryone began, in c.
func StopEveryone(c *config.Config, profileID string) {
	c.Schedule.AllBrokers = slices.DeleteFunc(slices.Clone(c.Schedule.AllBrokers), func(id string) bool { return id == profileID })
	c.Schedule.SendRequests = false
}

// WithEveryone is c as a start for the profile leaves it.
func WithEveryone(c *config.Config, profileID string) *config.Config {
	next := *c
	next.Schedule.Enabled = true
	next.Schedule.AllBrokers = append(slices.DeleteFunc(slices.Clone(c.Schedule.AllBrokers), func(id string) bool { return id == profileID }), profileID)
	return &next
}

// whom is who automatic runs write to for a profile.
type whom int

const (
	nobody whom = iota
	otherBrokers
	allBrokers // the operators too
)

func writesTo(c *config.Config, runs bool, profileID string) whom {
	switch {
	case !runs || !c.Schedule.SendsFor(profileID):
		return nobody
	case c.Schedule.SendRequests:
		return allBrokers
	}
	return otherBrokers
}

// alsoStarts is what runs do that a start for the profile under c turns on.
func (e *Env) alsoStarts(c *config.Config, profileID string) CycleWork {
	if c.Schedule.Enabled || e.OS.Installed() {
		return CycleWork{}
	}
	return WorkOf(WithEveryone(c, profileID))
}

// OnlyStarts refuses a start for the profile under c that would make the runs
// send requests to anyone besides its other brokers. Turning the runs on does,
// when they are to send for someone else as well. What else the runs then do is
// returned, for the question to name.
func (e *Env) OnlyStarts(c *config.Config, profileID string) (CycleWork, error) {
	runs, next := c.Schedule.Enabled || e.OS.Installed(), WithEveryone(c, profileID)
	var also []string
	for _, p := range c.GetProfiles() {
		after := writesTo(next, true, p.ID)
		if after <= writesTo(c, runs, p.ID) || p.ID == profileID && after == otherBrokers {
			continue
		}
		if after == allBrokers {
			return CycleWork{}, Refusal{Blocked, "Nothing was started. Automation is set to email the whole broker list, so turning it on would also write to the people-search sites, for every profile. In Settings, under Automation, choose “Check my mailbox only” first."}
		}
		also = append(also, fmt.Sprintf("%q", p.ID))
	}
	if len(also) > 0 {
		return CycleWork{}, Refusal{Blocked, "Nothing was started. Automatic runs are off, and turning them on would also write to brokers again for " + strings.Join(also, ", ") + ". Switch to that profile and stop it on the Letters page first."}
	}
	return e.alsoStarts(c, profileID), nil
}

// checkEveryone refuses a start unless the letters as c has them, which may be
// newer than e, and what else starts are what token stands for.
func (e *Env) checkEveryone(c *config.Config, profileID, token string) error {
	p, err := c.GetProfile(profileID)
	if err != nil {
		return Refusal{Invalid, err.Error()}
	}
	if LettersBlock(c, p) != "" {
		return Refusal{Blocked, "Nothing was started, because Outis can’t send your letters yet."}
	}
	if _, err := e.OnlyStarts(c, profileID); err != nil {
		return err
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
