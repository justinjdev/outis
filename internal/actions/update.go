// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"fmt"
	"io/fs"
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
	profiles, whole := profileProblem(next), problem(next.Validate())
	letter := letterProblem(next)
	if err := change(next); err != nil {
		return nil, err
	}
	// Only what the change broke: a mail account that isn't connected yet must
	// not stand in the way of other settings.
	now := profileProblem(next)
	if now == profiles && profiles == "" {
		now, profiles = problem(next.Validate()), whole
	}
	if now != "" && now != profiles {
		return nil, Refusal{Invalid, now}
	}
	if now := letterProblem(next); now != "" && now != letter {
		return nil, Refusal{Invalid, now}
	}
	return next, nil
}

func problem(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

// profileProblem is config.Validate without the mail account.
func profileProblem(cfg *config.Config) string {
	c := *cfg
	c.Options.SendMode = "manual"
	return problem(c.Validate())
}

func letterProblem(cfg *config.Config) string {
	text := cfg.Options.CustomTemplate
	if strings.TrimSpace(text) != "" {
		if err := template.CheckCustom(text); err != nil {
			return "Custom template: " + err.Error()
		}
	} else if cfg.Options.Template == template.CustomName {
		return "Write the custom template text first, or pick a built-in template"
	}
	return ""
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
