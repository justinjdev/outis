// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/drumandbytes/delistd/internal/broker"
	"github.com/drumandbytes/delistd/internal/config"
	"github.com/drumandbytes/delistd/internal/history"
	"github.com/drumandbytes/delistd/internal/schedule"
	"github.com/spf13/cobra"
)

// autoInboxDays covers the gap between runs with room to spare; replies
// already stored are skipped by AddBrokerResponse's dedup.
const autoInboxDays = 7

// maxAutoLog is when auto.log (launchd's stdout/stderr file) gets rotated
// to auto.log.1 at the start of a run.
const maxAutoLog = 5 << 20

func autoCmd() *cobra.Command {
	var once bool
	var every time.Duration

	cmd := &cobra.Command{
		Use:   "auto",
		Short: "Check the inbox, and send due removal requests if you chose that, once or on a loop",
		Long: `Run one unattended cycle for every profile: scan each configured inbox for
replies. First send to the brokers that are due, for a profile whose person
approved it on the Letters page, or for all with schedule.send_requests on. The
resend wait applies as with 'delistd send', and at most schedule.daily_limit
emails (50 by default) go out a day.

'delistd schedule install' has the OS run 'delistd auto --once' every 6 hours.
Where that isn't available (Windows, containers) or wanted, run 'delistd auto'
in the foreground and it loops every --every until stopped.

Only one cycle runs at a time across all modes; a run that finds another in
progress exits quietly.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if once {
				mode := "once"
				if schedule.UnderOSJob() {
					mode = "os"
				} else if os.Getenv("DELISTD_AUTO_MODE") == "serve" {
					mode = "serve" // started by the web UI's scheduler
				}
				return runAutoCycle(mode)
			}
			if !cmd.Flags().Changed("every") {
				if cfg, err := config.LoadWithoutPasswords(resolveConfigPath()); err == nil {
					every = schedule.IntervalFor(cfg.Schedule.IntervalHours)
				}
			}
			return runAutoLoop(every)
		},
	}

	cmd.Flags().BoolVar(&once, "once", false, "Run one cycle and exit")
	cmd.Flags().DurationVar(&every, "every", schedule.Interval, "Time between cycles in loop mode (minimum 1h; default is schedule.interval_hours, 6 if unset)")

	return cmd
}

func runAutoLoop(every time.Duration) error {
	if every < time.Hour {
		return fmt.Errorf("--every must be at least 1h, got %s", every)
	}
	if schedule.Installed() {
		return fmt.Errorf("the OS scheduler already runs these cycles ('delistd schedule status'); run 'delistd schedule remove' first to loop here instead")
	}
	// Ask for the passphrase (if one is set) once, up front, so the loop never stalls on it later.
	if cfg, err := config.Load(resolveConfigPath()); err == nil {
		if err := cfg.Unlock(); err != nil {
			return err
		}
	}

	for {
		if err := runAutoCycle("loop"); err != nil {
			// Keep looping: the next cycle may well succeed (flaky IMAP,
			// provider rate limit), and the error is in the state file.
			fmt.Fprintf(os.Stderr, "cycle failed: %v\n", err)
		}
		fmt.Printf("Next cycle at %s\n", time.Now().Add(every).Format("2006-01-02 15:04"))

		if waitForNextCycle(every) {
			return nil
		}
	}
}

// waitForNextCycle reports whether to stop. Signals are caught only here:
// mid-cycle Ctrl+C just kills the process, which is safe (history is per
// broker, the OS drops the lock). A var so tests can end the loop.
var waitForNextCycle = func(every time.Duration) (stop bool) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	select {
	case <-ctx.Done():
		return true
	case <-time.After(every):
		return false
	}
}

// holdingCycleLock tells runSend this process already holds the cycle lock:
// a second flock on the same file from one process would fail.
var holdingCycleLock bool

func runAutoCycle(mode string) error {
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
		fmt.Println("Another Delistd cycle is already running - skipping this one.")
		return nil
	}
	defer release()
	holdingCycleLock = true
	defer func() { holdingCycleLock = false }()

	rotateLog(filepath.Join(dir, "auto.log"))

	start := time.Now()
	fmt.Printf("━━ Delistd cycle %s ━━\n", start.Format("2006-01-02 15:04:05"))
	cycleErr := autoCycle(cfgPath, start)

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

func autoCycle(cfgPath string, start time.Time) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	var errs []error
	if !cfg.Schedule.Sends() {
		fmt.Println("📬 Automatic runs only check your mailbox. To also write to data brokers, approve it on the Letters page or set schedule.send_requests to true.")
		if len(cfg.ConfiguredInboxes()) == 0 {
			fmt.Println("Nothing to do: no mailbox is connected.")
		}
	} else if cfg.IsManualSend() {
		fmt.Println("⏭️  send_mode is manual - skipping sends (they need you to send each email by hand).")
	} else {
		// Select each profile in turn, then restore the flag before monitoring.
		saved, savedExcluded := profileFlag, excludedIDs
		for _, p := range cfg.GetProfiles() {
			if !cfg.Schedule.SendsFor(p.ID) {
				continue
			}
			profileFlag, excludedIDs = p.ID, savedExcluded
			if !cfg.Schedule.SendRequests { // the approval left these to the person, one letter at a time
				excludedIDs = append(slices.Clone(savedExcluded), broker.OperatorIDs...)
			}
			held, err := answeredCompanies(cfg, cfgPath, p)
			if err != nil {
				errs = append(errs, fmt.Errorf("send (%s): %w", p.ID, err))
				continue
			}
			excludedIDs = append(slices.Clone(excludedIDs), held...)
			if err := runSendWithBudget(autoShare(cfg, p)); err != nil {
				errs = append(errs, fmt.Errorf("send (%s): %w", p.ID, err))
			}
		}
		profileFlag, excludedIDs = saved, savedExcluded
	}

	if len(cfg.ConfiguredInboxes()) > 0 {
		if err := runMonitor(autoInboxDays, false); err != nil {
			errs = append(errs, fmt.Errorf("inbox: %w", err))
		} else { // only on fresh answers; reading them can turn up a form
			errs = append(errs, readReplies(cfg, cfgPath), sendFormReplies(cfg, cfgPath))
		}
	}
	return errors.Join(errs...)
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
