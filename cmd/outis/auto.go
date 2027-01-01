// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/env"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/spf13/cobra"
)

// autoInboxDays covers the gap between runs with room to spare; replies
// already stored are skipped by AddBrokerResponse's dedup.
const autoInboxDays = 7

// maxAutoLog is when auto.log (launchd's stdout/stderr file) gets rotated
// to auto.log.1 at the start of a run.
const maxAutoLog = 5 << 20

func autoCmd() *cobra.Command {
	var passphraseStdin bool
	cmd := &cobra.Command{
		Use:   "auto",
		Short: "Run one automatic cycle: send the letters that are due and read new replies",
		Long: `Run one unattended cycle for every profile. First send to the brokers that are
due, for a profile whose person approved it on the Letters page, or for all with
schedule.send_requests on; at most schedule.daily_limit emails (50 by default)
go out a day. Then read each connected mailbox for replies.

The web app runs this for you, or installs it with the system's scheduler
(Settings). Only one cycle runs at a time: a run that finds another in progress
exits quietly.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := "once"
			if schedule.UnderOSJob() {
				mode = "os"
			} else if env.Get("AUTO_MODE") == "serve" {
				mode = "serve" // started by the web app
			}
			pass := ""
			if passphraseStdin {
				data, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
				if err != nil {
					return err
				}
				pass = string(data)
			}
			return runAutoCycle(mode, pass)
		},
	}
	// what schedulers installed so far pass; one cycle is all there is
	cmd.Flags().Bool("once", true, "Run one cycle and exit (always the case)")
	cmd.Flags().BoolVar(&passphraseStdin, "passphrase-stdin", false, "Read the passphrase from standard input")
	_ = cmd.Flags().MarkHidden("passphrase-stdin") // for the web app, which was given it
	return cmd
}

func runAutoCycle(mode, pass string) error {
	cfgPath := resolveConfigPath()
	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}

	release, ok, err := schedule.TryLock(dir)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Println("Another Outis cycle is already running - skipping this one.")
		return nil
	}
	defer release()

	rotateLog(filepath.Join(dir, schedule.LogFile))

	start := time.Now()
	fmt.Printf("━━ Outis cycle %s ━━\n", start.Format("2006-01-02 15:04:05"))
	cycleErr := autoCycle(cfgPath, pass)
	if mode == "os" && errors.Is(cycleErr, config.ErrLocked) {
		cycleErr = fmt.Errorf("%w. Your computer's scheduler can't enter it: in Settings, choose to run while the web app is open instead", cycleErr)
	}

	state := schedule.State{LastRun: start, Mode: mode, Sent: sentSince(cfgPath, start)}
	if cycleErr != nil {
		state.Error = cycleErr.Error()
	}
	if err := schedule.SaveState(dir, state); err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  %v\n", err)
	}
	return cycleErr
}

// autoShare divides the automatic limit among profiles using the same mailbox.
// applyDailyCap still enforces the rolling limit when the share rounds up to one.
func autoShare(cfg *config.Config, p config.NamedProfile) int {
	return max(1, cfg.AutoDailyLimit()/len(cfg.MailboxProfileIDs(p)))
}

func autoCycle(cfgPath, pass string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	// Before the first letter: without the passphrase each one would fail.
	sends := cfg.Schedule.Sends() && !cfg.IsManualSend() && !cfg.Options.DryRun
	if cfg.PassphraseProtected && (sends || len(cfg.ConfiguredInboxes()) > 0) {
		if pass != "" {
			if err := cfg.CheckPassphrase(pass); err != nil {
				return fmt.Errorf("the passphrase entered in the web app does not open the stored passwords: %w", err)
			}
			config.SetPassphrase(pass)
		}
		if err := cfg.Unlock(); err != nil {
			return err
		}
	}

	var errs []error
	switch {
	case !cfg.Schedule.Sends():
		fmt.Println("📬 Automatic runs only check your mailbox. To also write to data brokers, approve it on the Letters page.")
		if len(cfg.ConfiguredInboxes()) == 0 {
			fmt.Println("Nothing to do: no mailbox is connected.")
		}
	case cfg.IsManualSend():
		fmt.Println("⏭️  send_mode is manual - skipping sends (they need you to send each email by hand).")
	case cfg.Options.DryRun:
		fmt.Println("🔍 options.dry_run is on - no letters are sent.")
	default:
		for _, p := range cfg.GetProfiles() {
			if !cfg.Schedule.SendsFor(p.ID) {
				continue
			}
			if err := sendDue(cfg, cfgPath, p); err != nil {
				errs = append(errs, fmt.Errorf("send (%s): %w", p.ID, err))
			}
		}
	}

	if len(cfg.ConfiguredInboxes()) > 0 {
		if err := scanInboxes(cfg, cfgPath, autoInboxDays); err != nil {
			errs = append(errs, fmt.Errorf("inbox: %w", err))
		} else { // only on fresh answers; reading them can turn up a form
			errs = append(errs, readReplies(cfg, cfgPath), sendFormReplies(cfg, cfgPath))
		}
	}
	return errors.Join(errs...)
}

// notToWrite are the companies a cycle leaves out for p.
func notToWrite(cfg *config.Config, cfgPath string, p config.NamedProfile) ([]string, error) {
	held, err := answeredCompanies(cfg, cfgPath, p)
	if err != nil {
		return nil, err
	}
	out := slices.Concat(cfg.Options.ExcludedBrokers, held)
	if !cfg.Schedule.SendRequests { // the approval left these to the person, one letter at a time
		out = append(out, broker.OperatorIDs...)
	}
	return out, nil
}

// sentSince counts this cycle's sends (since start) across all profiles, for
// the state file. Not the per-mailbox daily cap: that is checked in send.
func sentSince(cfgPath string, start time.Time) int {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return 0
	}
	store, err := openHistoryStore(history.DBPathFor(cfgPath))
	if err != nil {
		return 0
	}
	defer func() { _ = store.Close() }()
	var ids []string
	for _, p := range cfg.GetProfiles() {
		ids = append(ids, p.ID)
	}
	// one pass over every profile, so nothing counts twice; includes sends only the journal holds
	n, err := store.CountSentSinceProfiles(ids, start)
	if err != nil {
		return 0
	}
	return n
}

// rotateLog moves an oversized auto.log aside. launchd reopens the file for
// every run, so the next run writes a fresh one.
func rotateLog(path string) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxAutoLog {
		_ = os.Rename(path, path+".1")
	}
}
