// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/history"
)

const (
	excludedBrokers = "options.excluded_brokers"
	excludedKinds   = "options.excluded_categories"
	customTemplate  = "options.custom_template"
	replyLetters    = "ai_replies.letters"
	formReply       = "options.form_reply_approved"
)

// Setting is a new value for one setting: its config.yaml path, and the value
// as its config.Key takes it. ai_replies.letters also takes the letters' IDs,
// and options.form_reply_approved true or false for the wording as it is now.
type Setting struct{ Name, Value string }

// SettingChange is what one Setting does, with the values as they are saved.
type SettingChange struct {
	Name, Before, After string
	Rule                config.Rule
}

// SettingsPlan is what ChangeSettings would do to the config in Env.Cfg.
type SettingsPlan struct {
	Changes []SettingChange // without the settings that stay the same
	Asks    bool            // the person must say yes first
	State   string          // stands for every setting there is now
	After   *config.Config  // never saved as it is
}

// CheckSetting says what is wrong with a value, by the rules every way of
// changing that setting shares. It knows nothing of the other settings.
func CheckSetting(name, value string) error {
	k, ok := config.LookupKey(name)
	if !ok {
		return fmt.Errorf("there is no setting %q", name)
	}
	return k.Set(&config.Config{}, value)
}

// SettingValue is a setting as a person can read it: approved wordings by
// letter, not by fingerprint.
func SettingValue(c *config.Config, name string) string {
	switch name {
	case replyLetters:
		var ids []string
		for _, l := range aireply.Letters {
			if aireply.Approved(c, l.ID) {
				ids = append(ids, l.ID)
			}
		}
		return strings.Join(ids, ",")
	case formReply:
		return fmt.Sprint(formreply.Approved(c))
	}
	if k, ok := config.LookupKey(name); ok {
		return k.Get(c)
	}
	return ""
}

// PlanSettings works out a change and saves nothing. A setting that has to be
// changed on its page is a Blocked refusal, a wrong value an Invalid one.
func (e *Env) PlanSettings(in []Setting) (SettingsPlan, error) { return e.planSettings(e.Cfg, in) }

// ChangeSettings saves all the changes or none. It doesn't ask the person: the
// caller does, when the plan says so. If what the plan said no longer holds,
// nothing is saved and it is a Changed refusal.
func (e *Env) ChangeSettings(in []Setting) error {
	seen, err := e.PlanSettings(in)
	if err != nil || len(seen.Changes) == 0 {
		return err
	}
	return e.Update(func(c *config.Config) error {
		now, err := e.planSettings(c, in)
		if err != nil {
			return err
		}
		if !slices.Equal(now.Changes, seen.Changes) || seen.Asks && now.State != seen.State {
			return Refusal{Changed, "The settings were changed in the meantime. Nothing was saved."}
		}
		*c = *now.After
		return nil
	})
}

func (e *Env) planSettings(cfg *config.Config, in []Setting) (SettingsPlan, error) {
	var plan SettingsPlan
	if cfg == nil {
		return plan, Refusal{Blocked, "Finish setup first."}
	}
	in = slices.Clone(in)
	seen := map[string]bool{}
	for i, s := range in {
		in[i].Name = strings.ToLower(strings.TrimSpace(s.Name))
		name := in[i].Name
		if seen[name] {
			return plan, Refusal{Invalid, fmt.Sprintf("%s is given twice. Nothing was saved.", name)}
		}
		seen[name] = true
		if config.RuleFor(name, cfg, cfg) == config.RulePage {
			return plan, Refusal{Blocked, fmt.Sprintf("%s can only be changed by you, on the %s page in Outis. Nothing was saved.", name, SettingPage(name))}
		}
		if _, ok := config.LookupKey(name); !ok {
			return plan, Refusal{Invalid, fmt.Sprintf("There is no setting %q. Nothing was saved.", name)}
		}
	}
	// the list decides which companies there are, and "custom" needs its text
	rank := map[string]int{"options.broker_list": -1, "options.template": 1}
	slices.SortStableFunc(in, func(a, b Setting) int { return rank[a.Name] - rank[b.Name] })

	after, err := Change(cfg, func(c *config.Config) error {
		for _, s := range in {
			if err := e.set(cfg, c, s); err != nil {
				return Refusal{Invalid, fmt.Sprintf("%s: %s. Nothing was saved.", s.Name, err)}
			}
		}
		if cfg.IsManualSend() && !c.IsManualSend() && !c.Email.Configured() {
			return Refusal{Blocked, "Outis needs your email account before it can send by itself. Add it on its page first. Nothing was saved."}
		}
		return nil
	})
	if err != nil {
		return plan, err
	}
	if err := e.StartBlocked(cfg, after); err != nil {
		return plan, err
	}
	for _, s := range in {
		k, _ := config.LookupKey(s.Name)
		c := SettingChange{s.Name, k.Get(cfg), k.Get(after), config.RuleFor(s.Name, cfg, after)}
		if c.Before != c.After {
			plan.Changes = append(plan.Changes, c)
			plan.Asks = plan.Asks || c.Rule != config.RuleFree
		}
	}
	plan.State, plan.After = SettingsState(cfg), after
	return plan, nil
}

// SettingPage is where a setting that is config.RulePage can be changed.
func SettingPage(name string) string {
	if name == "schedule.all_brokers" {
		return "Letters"
	}
	return "Settings"
}

// set puts one setting in c, which starts as a copy of cfg.
func (e *Env) set(cfg, c *config.Config, s Setting) error {
	if err := plainText(s); err != nil {
		return err
	}
	value := s.Value
	k, _ := config.LookupKey(s.Name)
	if strings.TrimSpace(value) == k.Get(cfg) { // also one the file holds but that can't be set here
		return nil
	}
	var err error
	switch s.Name {
	case excludedKinds:
		if err := e.checkKinds(cfg, c, value); err != nil {
			return err
		}
	case excludedBrokers:
		if value, err = e.brokerIDs(cfg, c, value); err != nil {
			return err
		}
	case replyLetters:
		var digests []string
		for _, v := range filled(strings.Split(strings.ToLower(value), ",")) {
			i := slices.IndexFunc(aireply.Letters, func(l aireply.Letter) bool { return v == l.ID || v == aireply.Digest(l.ID) })
			if i < 0 {
				return fmt.Errorf("%q is not one of the letters there are now", v)
			}
			digests = append(digests, aireply.Digest(aireply.Letters[i].ID))
		}
		value = strings.Join(digests, ",")
	case formReply:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", formreply.Digest():
			value = formreply.Digest()
		case "false", "":
			value = ""
		default:
			return fmt.Errorf("%q is not true or false", s.Value)
		}
	}
	return k.Set(c, value)
}

// plainText refuses what a person reading the value would not see. Only the
// text of a letter has more than one line.
func plainText(s Setting) error {
	value := strings.TrimSpace(strings.ReplaceAll(s.Value, "\r\n", "\n"))
	if history.HasHidden(value) {
		return errors.New("the value holds characters that can't be seen. Write it again in plain text")
	}
	if s.Name != customTemplate && strings.ContainsAny(value, "\n\t") {
		return errors.New("the value can't have line breaks or tabs")
	}
	return nil
}

// brokerIDs is a list of companies to skip, by ID. What was in the list already
// stays as it was written; anything new must be a company Outis knows, because
// a misspelled one would still be written to.
func (e *Env) brokerIDs(cfg, c *config.Config, value string) (string, error) {
	known, err := e.knownBrokers(cfg, c)
	if err != nil {
		return "", err
	}
	var ids, unknown []string
	for _, v := range filled(strings.Split(value, ",")) {
		same := func(s string) bool { return strings.EqualFold(s, v) }
		if i := slices.IndexFunc(cfg.Options.ExcludedBrokers, same); i >= 0 {
			ids = append(ids, cfg.Options.ExcludedBrokers[i])
			continue
		}
		var found []string
		for _, b := range known {
			if same(b.ID) {
				found = []string{b.ID}
				break
			}
			if same(b.Name) && !slices.Contains(found, b.ID) {
				found = append(found, b.ID)
			}
		}
		unknown = append(unknown, config.UnknownBrokers([]string{v}, func(string) bool { return len(found) > 0 })...)
		ids = append(ids, found...)
	}
	if len(unknown) > 0 {
		return "", fmt.Errorf("no company with the ID or name %q. Use the IDs from the broker list", strings.Join(unknown, ", "))
	}
	return strings.Join(ids, ","), nil
}

// knownBrokers is every company c could write to.
func (e *Env) knownBrokers(cfg, c *config.Config) ([]broker.Broker, error) {
	var known []broker.Broker
	if e.Brokers != nil {
		known = e.Brokers.Brokers
	}
	if db, err := Relist(e.BrokerOverride, cfg, c); err != nil {
		return nil, err
	} else if db != nil {
		known = db.Brokers
	}
	if e.BrokerOverride == "" { // the people-search letters use this list
		db, err := broker.BuiltIn()
		if err != nil {
			return nil, err
		}
		known = slices.Concat(known, db.Brokers)
	}
	return known, nil
}

// checkKinds is brokerIDs for kinds of company: a misspelled one would exclude
// nobody.
func (e *Env) checkKinds(cfg, c *config.Config, value string) error {
	known, err := e.knownBrokers(cfg, c)
	if err != nil {
		return err
	}
	kinds := map[string]bool{}
	for _, b := range known {
		if b.Category != "" {
			kinds[strings.ToLower(b.Category)] = true
		}
	}
	had := broker.Set(cfg.Options.ExcludedCategories)
	for _, v := range filled(strings.Split(strings.ToLower(value), ",")) {
		if !kinds[v] && !had[v] {
			return fmt.Errorf("no kind of company called %q. There are %s", v, strings.Join(slices.Sorted(maps.Keys(kinds)), ", "))
		}
	}
	return nil
}

// SettingsState stands for every setting, without any secret.
func SettingsState(c *config.Config) string {
	all := map[string]string{"schedule.all_brokers": strings.Join(c.Schedule.AllBrokers, ","), "ai_replies.daily_to": c.AIReplies.DailyTo}
	for _, k := range config.Keys {
		all[k.Name] = k.Get(c)
	}
	b, _ := json.Marshal(all) // a map of strings can't fail
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
