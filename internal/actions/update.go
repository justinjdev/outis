// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/template"
)

// Change is a checked copy of cfg with change applied; cfg is nil before setup.
// It saves nothing. A result that could not be used is an Invalid refusal.
func Change(cfg *config.Config, change func(*config.Config) error) (*config.Config, error) {
	next := &config.Config{}
	if cfg != nil {
		next = cfg.Clone()
	}
	before := problems(next)
	if err := change(next); err != nil {
		return nil, err
	}
	// Only what the change broke: a mail account that isn't connected yet, or
	// someone else's profile, must not stand in the way.
	for _, p := range problems(next) {
		if !slices.Contains(before, p) {
			return nil, Refusal{Invalid, p}
		}
	}
	return next, nil
}

// problems is everything wrong with cfg. config.Validate stops at the first
// problem, so it gets one thing at a time to look at, with the rest filled in.
func problems(cfg *config.Config) []string {
	var found []string
	add := func(err error) {
		if err != nil {
			found = append(found, err.Error())
		}
	}
	check := func(profiles ...config.NamedProfile) {
		c := *cfg
		c.Options.EnglishCopy, c.Profiles = nil, profiles
		add(c.Validate())
	}
	var bare []config.NamedProfile // named, reachable and on the shared account
	for _, p := range cfg.GetProfiles() {
		named, reachable := p, p
		named.FirstName, named.LastName = "x", "x"
		reachable.Email = "x"
		whole := named
		whole.Email = "x"
		check(named)
		check(reachable)
		check(whole)
		whole.Mail = nil
		check(whole)
		for _, other := range bare {
			check(other, whole) // the same ID twice
		}
		bare = append(bare, whole)
	}
	for _, kind := range cfg.Options.EnglishCopy {
		add(config.Options{EnglishCopy: []string{kind}}.CheckEnglishCopy())
	}

	o := cfg.Options
	if strings.TrimSpace(o.CustomTemplate) != "" {
		if err := template.CheckCustom(o.CustomTemplate); err != nil {
			found = append(found, "Custom template: "+err.Error())
		}
	} else if o.Template == template.CustomName {
		found = append(found, "Write the custom template text first, or pick a built-in template")
	}
	if o.Template != "" && o.Template != template.CustomName && !slices.Contains(config.BuiltinTemplates, o.Template) {
		found = append(found, "Unknown template")
	}
	return found
}

// Relist loads the broker list when the settings that pick it differ between
// was and now, and is nil when they don't. Either config may be nil.
func Relist(override string, was, now *config.Config) (*broker.BrokerDatabase, error) {
	var a, b config.Options
	if was != nil {
		a = was.Options
	}
	if now != nil {
		b = now.Options
	}
	if override != "" || a.BrokerFile == b.BrokerFile && strings.EqualFold(a.BrokerList, b.BrokerList) {
		return nil, nil
	}
	db, err := broker.LoadList(override, b.BrokerFile, b.BrokerList)
	if err != nil {
		return nil, Refusal{Invalid, "Can't read the broker list: " + err.Error()}
	}
	return db, nil
}

// AsRefusal makes a password that needs the passphrase a Locked refusal, and
// leaves any other error as it is.
func AsRefusal(err error) error {
	if errors.Is(err, config.ErrLocked) {
		return Refusal{Locked, "A passphrase protects your mail password. Open Outis and enter it there first."}
	}
	return err
}

// updateFile is Env.Update for a process without a web server.
func (e *Env) updateFile(change func(*config.Config) error) error {
	release, err := config.Lock(e.ConfigPath)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := config.Load(e.ConfigPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	next, err := Change(cfg, change)
	if err != nil {
		return AsRefusal(err)
	}
	list, err := Relist(e.BrokerOverride, e.Cfg, next)
	if err != nil {
		return err
	}
	if err := config.Save(e.ConfigPath, next); err != nil {
		return AsRefusal(err)
	}
	if next, err = config.Load(e.ConfigPath); err == nil { // fills the defaults
		err = e.Engine.UseConfig(next)
	}
	if err != nil {
		return fmt.Errorf("saved, but it can't be used: %w", err)
	}
	e.Cfg = next
	if list != nil {
		e.Brokers = list
	}
	return nil
}
