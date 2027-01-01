// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package actions holds the steps the web pages and the assistant tools share.
// It knows nothing of HTTP or MCP.
package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/template"
)

// Env is what one action works with. Build a new one for each action, so it
// sees the current config.
type Env struct {
	Cfg            *config.Config // nil before setup; never change it in place
	ConfigPath     string
	DataDir        string
	BrokerOverride string // a broker list named on the command line
	Store          *history.Store
	Engine         *template.Engine
	Brokers        *broker.BrokerDatabase
	By             string // "web" or "mcp:<client>", for history

	// Update locks the config, reads it again, lets the func change it, checks
	// it and saves it; an error saves nothing. The func gets an empty config
	// before setup, and must replace slices, not change them in place.
	// Afterwards Cfg is the saved one, and Brokers the list it picks. It is not
	// reentrant.
	Update func(func(*config.Config) error) error
	// Reload reads the current config during a long send; nil reads ConfigPath.
	Reload func() (*config.Config, error)
	// Busy reports a send of the caller's own; nil means it has none.
	Busy func(profileID string) bool
	OS   OSSchedule
	// StartRun starts an automatic run now, and reports false when something is
	// already sending. nil where there is no way to; call RunNow.
	StartRun func() bool
}

// OSSchedule is the computer's own scheduler, replaced in tests.
type OSSchedule struct {
	Installed func() bool
	Install   func(schedule.Job) error
	Remove    func() error
}

// RefusalKind is why an action was refused.
type RefusalKind string

const (
	Changed RefusalKind = "changed" // not what the person was shown any more
	Blocked RefusalKind = "blocked" // a setting or missing setup is in the way
	Busy    RefusalKind = "busy"    // something else is sending
	Invalid RefusalKind = "invalid" // the input is wrong
	Locked  RefusalKind = "locked"  // the passphrase is needed
)

// Refusal is the error for an action that did nothing, with a reason for the
// person. Find it with errors.As and a Refusal, not a pointer.
type Refusal struct {
	Kind RefusalKind
	Text string
}

func (r Refusal) Error() string { return r.Text }

// Load builds an Env from the files, for a process without a web server. No
// config yet is not an error: Cfg is then nil.
func Load(configPath, brokerOverride string, store *history.Store, by string) (*Env, error) {
	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}
	cfg, err := config.Load(configPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	engine, err := template.NewEngine()
	if err != nil {
		return nil, err
	}
	e := &Env{
		Cfg: cfg, ConfigPath: configPath, DataDir: filepath.Dir(configPath), BrokerOverride: brokerOverride,
		Store: store, Engine: engine, By: by,
		OS: OSSchedule{Installed: schedule.Installed, Install: schedule.Install, Remove: schedule.Remove},
	}
	e.Update = e.updateFile
	var opts config.Options
	if cfg != nil {
		opts = cfg.Options
	}
	if e.Brokers, err = broker.LoadList(brokerOverride, opts.BrokerFile, opts.BrokerList); err != nil {
		return nil, fmt.Errorf("failed to load brokers: %w", err)
	}
	if err := engine.UseConfig(cfg); err != nil {
		return nil, fmt.Errorf("custom template: %w", err)
	}
	return e, nil
}

// RunNow starts an automatic run.
func (e *Env) RunNow() error {
	if e.StartRun == nil {
		return Refusal{Blocked, "A run can only be started from the Outis web app."}
	}
	if !e.StartRun() {
		return Refusal{Busy, "Something is already sending. Try again once it finishes."}
	}
	return nil
}

// RequestTemplate is the letter template configured for p.
func (e *Env) RequestTemplate(p config.Profile) string {
	if e.Cfg != nil {
		return e.Cfg.RequestTemplate(p)
	}
	return "gdpr"
}

// LetterFor is the letter a send to b gets now: the configured one or its
// follow-up (options.followup).
func (e *Env) LetterFor(p config.NamedProfile, b broker.Broker) email.Letter {
	follow := e.Cfg != nil && e.Cfg.Options.FollowUp
	return email.ChooseLetter(e.Store, follow, e.RequestTemplate(p.Profile), p.ID, b, time.Now())
}
