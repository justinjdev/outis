// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/browser"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/datadir"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/playbook"
)

// playbookBrowser is what runPlaybook needs from browser.Browser; tests stub
// it so nothing opens.
type playbookBrowser interface {
	RunPlaybook(p playbook.Playbook, brokerID string, submit bool) (*browser.PlaybookResult, error)
	Close()
}

var newPlaybookBrowser = func(cfg browser.BrowserConfig, p *config.Profile) (playbookBrowser, error) {
	return browser.New(cfg, p, nil)
}

// playbookBrokers maps a playbook's site to the broker its request goes to,
// where they are not the same entry.
var playbookBrokers = map[string]string{"411.com": "whitepages"}

func playbookCmd() *cobra.Command {
	var submit bool
	cmd := &cobra.Command{
		Use:   "playbook [site]",
		Short: "Send an opt-out form that needs no person",
		Long: `Runs a site's opt-out form from start to finish by a known list of steps.

Without a site it lists the known ones and whether they can run for your profile.
With a site it opens the form, fills it in and shows what would be sent. Only
--submit sends it, and it counts as sent only when the site confirms it.

It stops at a CAPTCHA without sending anything.

Examples:
  delistd playbook
  delistd playbook 411.com
  delistd playbook 411.com --submit`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if submit {
					return errors.New("--submit needs a site")
				}
				return listPlaybooks()
			}
			return runPlaybook(args[0], submit)
		},
	}
	cmd.Flags().BoolVar(&submit, "submit", false, "Send the form once it is filled in")
	return cmd
}

func listPlaybooks() error {
	cfg, err := config.Load(resolveConfigPath())
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	profile, err := resolveProfile(cfg)
	if err != nil {
		return err
	}
	all, err := playbook.Builtin()
	if err != nil {
		return err
	}
	for _, p := range all {
		if err := browser.CheckPlaybook(p, &profile.Profile); err != nil {
			fmt.Printf("%s: %v\n", p.URL, err)
			continue
		}
		fmt.Printf("%s: can run\n", p.URL)
	}
	return nil
}

func runPlaybook(site string, submit bool) error {
	cfg, err := config.Load(resolveConfigPath())
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	profile, err := resolveProfile(cfg)
	if err != nil {
		return err
	}
	if submit && cfg.Options.DryRun {
		return errors.New("options.dry_run is on, so nothing is submitted")
	}
	all, err := playbook.Builtin()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(p playbook.Playbook) bool { return p.URL == site })
	if i < 0 {
		return fmt.Errorf("no playbook for %q; 'delistd playbook' lists them", site)
	}
	p := all[i]

	brokerID, brokerName := p.URL, p.Name
	if id, ok := playbookBrokers[p.URL]; ok {
		brokerID = id
	}
	db, err := broker.LoadList(brokerFile, cfg.Options.BrokerFile, cfg.Options.BrokerList)
	if err != nil {
		return fmt.Errorf("failed to load brokers: %w", err)
	}
	if b := db.FindByID(brokerID); b != nil {
		brokerName = b.Name
	}

	// opened before the form, so a request that goes out can be recorded
	store, err := openHistoryStore(history.DBPathFor(resolveConfigPath()))
	if err != nil {
		return fmt.Errorf("failed to initialize history: %w", err)
	}
	defer func() { _ = store.Close() }()
	if submit {
		statuses, err := store.GetAllBrokerStatuses(profile.ID)
		if err != nil {
			return fmt.Errorf("failed to check send history: %w", err)
		}
		if st, ok := statuses[brokerID]; ok && !history.MatchesFilter("eligible", &st, time.Now(), cfg.Options.ResendRecheck()) {
			return fmt.Errorf("%s was already asked on %s; it is too soon to ask again", brokerName, st.LastSent.Format("2006-01-02"))
		}
	}

	home, _ := os.UserHomeDir()
	browserCfg := browser.DefaultConfig()
	browserCfg.UserAgent = "" // Chrome's own
	browserCfg.Headless = cfg.Pipeline.Headless()
	browserCfg.ScreenshotDir = filepath.Join(datadir.Of(home), "screenshots")
	if cfg.Pipeline.BrowserTimeoutSec > 0 {
		browserCfg.Timeout = time.Duration(cfg.Pipeline.BrowserTimeoutSec) * time.Second
	}
	b, err := newPlaybookBrowser(browserCfg, &profile.Profile)
	if err != nil {
		return fmt.Errorf("failed to create browser: %w", err)
	}
	defer b.Close()

	res, err := b.RunPlaybook(p, brokerID, submit)
	if err != nil {
		return fmt.Errorf("nothing was submitted: %w", err)
	}
	for _, f := range res.Fields {
		fmt.Printf("  %s: %s\n", f.Name, f.Value)
	}
	if res.ScreenshotPath != "" {
		fmt.Printf("Screenshot: %s\n", res.ScreenshotPath)
	}

	record := &history.Record{
		ProfileID: profile.ID, BrokerID: brokerID, BrokerName: brokerName, Template: history.MethodForm,
		SentAt: time.Now(), SentMethod: history.MethodForm,
	}
	switch res.Outcome {
	case browser.PlaybookReady:
		fmt.Println("Form filled in. Nothing was submitted; add --submit to send it.")
		return nil
	case browser.PlaybookBlocked:
		return fmt.Errorf("nothing was submitted, the site asks for a human: %s", res.Detail)
	case browser.PlaybookSubmitted:
		record.Status = history.StatusSent
		fmt.Printf("Submitted: %s confirmed it.\n", p.URL)
	default:
		record.Status, record.Error = history.StatusUnconfirmed, res.Detail
		fmt.Printf("Not verified: %s. It may have gone, so it is not sent again for now.\n", res.Detail)
	}
	if err := store.Add(record); err != nil {
		return fmt.Errorf("the form went out but could not be recorded, do not submit it again: %w", err)
	}
	if res.Outcome == browser.PlaybookSubmitted {
		return store.UpdatePipelineStatus(profile.ID, brokerID, history.PipelineFormFilled)
	}
	return nil
}
