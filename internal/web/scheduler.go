// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
)

// The in-app scheduler is the fallback for when the OS job isn't installed:
// while schedule.enabled is set, serve runs `outis auto --once` every
// schedule.Interval. Running the CLI cycle as a child process (rather than a
// second implementation here) keeps one send/scan path, one lock and one
// state file for every mode.

// cycleExecutable is the binary a cycle re-runs; tests swap it for a stub.
var cycleExecutable = os.Executable

// runScheduler checks once a minute whether a cycle is due, until ctx ends.
func (s *Server) runScheduler(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if s.cycleDue() {
			s.startCycle()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// inAppScheduling reports whether serve is the one scheduling cycles.
func (s *Server) inAppScheduling() bool {
	cfg := s.getConfig()
	return !s.local && cfg != nil && cfg.Schedule.Enabled && !s.osInstalled()
}

func (s *Server) cycleDue() bool {
	if !s.inAppScheduling() || s.jobManager.AnyActive() || s.cycleInProgress() {
		return false
	}
	st, err := schedule.LoadState(s.dataDir)
	if err != nil {
		log.Printf("Warning: %v", err)
		return false
	}
	// The state file is shared with the CLI and the OS job, so a recent
	// cycle from any mode counts, and restarting serve doesn't trigger one.
	hours := 0
	if cfg := s.getConfig(); cfg != nil {
		hours = cfg.Schedule.IntervalHours
	}
	if st != nil && strings.Contains(st.Error, config.ErrLocked.Error()) && config.PassphraseUnlocked() {
		return true // the last one only lacked what the person has entered since
	}
	return st == nil || time.Since(st.LastRun) >= schedule.IntervalFor(hours)
}

// startCycle launches one cycle in the background. It returns false if one
// started by this server is still running or a web send job is active.
// cycleMu makes that check and a "Send all" job start mutually exclusive
// (see handleAPISendAll), so the two can't pick the same brokers at once.
func (s *Server) startCycle() bool {
	s.cycleMu.Lock()
	if s.cycleRunning || s.jobManager.AnyActive() {
		s.cycleMu.Unlock()
		return false
	}
	s.cycleRunning = true
	s.cycleMu.Unlock()

	// resolved before the goroutine: a test that restores its stub early would
	// otherwise get the test binary, which re-runs the whole suite
	exe, err := cycleExecutable()

	go func() {
		defer func() {
			s.cycleMu.Lock()
			s.cycleRunning = false
			s.cycleMu.Unlock()
		}()
		if err != nil {
			log.Printf("Automatic run: can't find the outis binary: %v", err)
			return
		}
		args := []string{"auto", "--once", "--config", s.configPath}
		// whatever the loaded config says: the run reads the file, which another
		// process may have protected since
		pass := config.HeldPassphrase()
		if pass != "" {
			args = append(args, "--passphrase-stdin")
		}
		cmd := exec.Command(exe, args...) //nolint:gosec // runs our own binary with our own config path
		if pass != "" {
			cmd.Stdin = strings.NewReader(pass) // other programs can see arguments and the environment
		}
		cmd.Env = append(os.Environ(), "OUTIS_AUTO_MODE=serve")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if s.local {
			// Claude may close, and this server with it, long before the run ends:
			// it must need neither our output nor our terminal.
			out, err := os.OpenFile(filepath.Join(s.dataDir, schedule.LogFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				log.Printf("Automatic run: %v", err)
				return
			}
			defer func() { _ = out.Close() }()
			cmd.Stdout, cmd.Stderr = out, out
			schedule.Detach(cmd)
		}
		log.Printf("Automatic run starting")
		if err := cmd.Run(); err != nil {
			log.Printf("Automatic run finished with an error: %v", err)
			return
		}
		log.Printf("Automatic run finished")
	}()
	return true
}

// cycleInProgress reports whether any cycle (this server's, the CLI's or the
// OS job's) holds the shared lock right now.
func (s *Server) cycleInProgress() bool {
	release, ok, err := schedule.TryLock(s.dataDir)
	if err != nil {
		return false
	}
	if ok {
		release()
		return false
	}
	return true
}
