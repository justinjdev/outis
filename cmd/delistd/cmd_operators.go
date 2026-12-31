// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/email"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/template"
)

// operatorIDs are the companies that run the large US people-search sites and
// take requests by email. One letter to each names its other sites
// (also_covers); docs/findings-forms.md says where the grouping comes from.
var operatorIDs = []string{
	"mississippi-tornado-alley-llc", "truepeoplesearch", "family-tree-now-llc", "intelius", "beenverified",
	"infopay", "truthfinder", "instantcheckmate", "truth-now", "whitepages", "peoplefinders-llc",
}

// reviewOperators makes a send show every letter in full and wait for
// approval, and take its addresses from the built-in list.
var reviewOperators bool

func operatorsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "operators",
		Short: "Review, then send, letters to the big people-search companies",
		Long: `Writes one removal letter to each company behind the large US people-search
sites, asking it to cover all the sites it runs.

It shows every letter in full, then sends them only if you type "send".
Companies you already wrote to are left out until their wait is over.

Examples:
  delistd operators --dry-run          # only show the letters
  delistd operators
  delistd operators --exclude infopay`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkTexasLetter(); err != nil {
				return err
			}
			reviewOperators, brokerIDs = true, operatorIDs
			defer func() { reviewOperators, brokerIDs = false, nil }()
			return runSend()
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show the letters, without sending or asking")
	cmd.Flags().StringSliceVar(&excludedIDs, "exclude", nil, "Leave out these broker IDs (comma-separated or repeated)")
	return cmd
}

// checkTexasLetter refuses to cite another state's or country's law for a
// person who lives in Texas.
func checkTexasLetter() error {
	cfg, err := config.LoadWithoutPasswords(resolveConfigPath())
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	p, err := resolveProfile(cfg)
	if err != nil {
		return err
	}
	state := strings.TrimSpace(p.State)
	if t := cfg.RequestTemplate(p.Country); (strings.EqualFold(state, "TX") || strings.EqualFold(state, "Texas")) && t != "tdpsa" {
		return fmt.Errorf("your profile is in Texas but the letter is set to %q; run: delistd config set options.template tdpsa", t)
	}
	return nil
}

// approveLetters prints the letters exactly as they would go out and, unless
// this is a dry run, reports whether the person approved sending them.
func approveLetters(cfg *config.Config, p config.NamedProfile, brokers []broker.Broker, engine *template.Engine, store *history.Store) (bool, error) {
	letters := &email.Batch{Store: store, FollowUp: cfg.Options.FollowUp, Template: cfg.RequestTemplate(p.Country), Profile: p}
	for i, b := range brokers {
		msg, err := letters.Letter(b).Render(engine, p.Profile, b)
		if err != nil {
			return false, fmt.Errorf("failed to render the letter to %s: %w", b.Name, err)
		}
		fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n[%d/%d] %s\nTo: %s\nSubject: %s\n\n%s\n", i+1, len(brokers), b.Name, b.Email, msg.Subject, msg.Body)
	}
	fmt.Println("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
	if cfg.Options.DryRun {
		fmt.Printf("%d letters shown. Nothing was sent.\n", len(brokers))
		return false, nil
	}
	fmt.Printf("%d letters, to:\n", len(brokers))
	for _, b := range brokers {
		fmt.Printf("  %s (%s)\n", b.Name, b.Email)
	}
	answer := prompt(bufio.NewReader(os.Stdin), fmt.Sprintf("Sent mail cannot be recalled. Type \"send\" to send all %d: ", len(brokers)))
	if !strings.EqualFold(answer, "send") {
		fmt.Println("\nNothing was sent.")
		return false, nil
	}
	return true, nil
}
