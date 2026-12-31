// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package schedule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
)

// putOldJob writes the job files an earlier version installed.
func putOldJob(t *testing.T, name jobName, j Job) {
	t.Helper()
	files := map[string]string{name.plistPath(): strings.ReplaceAll(renderPlist(j), launchdLabel, name.launchd)}
	if goos == "linux" {
		service, timer := renderSystemd(j)
		files = map[string]string{name.unitPath(".service"): service, name.unitPath(".timer"): timer}
	}
	for p, content := range files {
		if err := writeFile(p, content); err != nil {
			t.Fatal(err)
		}
	}
}

// workingJob is a job whose program and config exist, with awkward characters in the paths.
func workingJob(t *testing.T) Job {
	t.Helper()
	exe := filepath.Join(t.TempDir(), `my "50%" $apps & co`, "delistd")
	if err := writeFile(exe, ""); err != nil {
		t.Skip("file name not allowed here:", err)
	}
	cfg := filepath.Join(filepath.Dir(exe), "config.yaml")
	return Job{Exe: exe, ConfigPath: cfg, LogPath: cfg + ".log"}
}

func eachOS(t *testing.T, f func(t *testing.T, calls *[]string)) {
	for _, platform := range []string{"darwin", "linux"} {
		t.Run(platform, func(t *testing.T) { f(t, fakeOS(t, platform)) })
	}
}

func TestAJobFromBeforeTheRenameCountsAsInstalled(t *testing.T) {
	eachOS(t, func(t *testing.T, _ *[]string) {
		j := workingJob(t)
		putOldJob(t, delistdName, j)
		if !Installed() || LegacyInstalled() {
			t.Errorf("Installed = %v, LegacyInstalled = %v; a job that still runs must stop the in-app one", Installed(), LegacyInstalled())
		}
		if err := os.Remove(j.Exe); err != nil {
			t.Fatal(err)
		}
		if Installed() || !LegacyInstalled() {
			t.Errorf("program gone: Installed = %v, LegacyInstalled = %v; the job no longer runs", Installed(), LegacyInstalled())
		}
	})
}

func TestTheOldestJobNeverCountsAsRunning(t *testing.T) {
	eachOS(t, func(t *testing.T, _ *[]string) {
		if LegacyInstalled() {
			t.Fatal("nothing is installed yet")
		}
		putOldJob(t, eraserName, workingJob(t))
		if Installed() || !LegacyInstalled() {
			t.Error("the eraser command is gone")
		}
	})
}

func TestInstallAndRemoveCleanUpOldJobs(t *testing.T) {
	eachOS(t, func(t *testing.T, calls *[]string) {
		for i, do := range []func() error{func() error { return Install(testJob) }, Remove} {
			name := []string{"install", "remove"}[i]
			for _, old := range oldNames {
				putOldJob(t, old, workingJob(t))
			}
			if err := do(); err != nil {
				t.Fatal(name, err)
			}
			if _, ok := oldJob(delistdName); ok || LegacyInstalled() {
				t.Errorf("%s left an old job behind", name)
			}
		}
		if Installed() {
			t.Error("still installed after Remove")
		}
		if !strings.Contains(strings.Join(*calls, "\n"), "delistd") {
			t.Errorf("the old job was never unloaded: %v", *calls)
		}
	})
}

func TestAFailedInstallKeepsTheOldJob(t *testing.T) {
	for platform, fail := range map[string]string{"darwin": "bootstrap", "linux": "enable"} {
		fakeOS(t, platform, fail)
		putOldJob(t, delistdName, workingJob(t))
		if err := Install(testJob); err == nil {
			t.Fatal("want an error")
		}
		if _, ok := oldJob(delistdName); !ok {
			t.Errorf("%s: the working job is gone and nothing replaced it", platform)
		}
	}
}

// replaceable is a config NewJob accepts, and a binary it can find.
func replaceable(t *testing.T) *config.Config {
	t.Helper()
	bin := filepath.Join(outsideTMPDIR(t), "outis")
	if err := writeFile(bin, ""); err != nil {
		t.Fatal(err)
	}
	stubExecutable(t, bin, nil)
	return &config.Config{
		Profiles: []config.NamedProfile{{ID: "jane", Profile: config.Profile{FirstName: "Jane", LastName: "Doe", Email: "jane@example.com"}}},
		Email:    config.EmailConfig{From: "jane@example.com", SMTP: config.SMTPConfig{Host: "smtp.example.com", Port: 465, Username: "jane"}},
		Schedule: config.Schedule{SendRequests: true, IntervalHours: 12},
	}
}

func TestReplaceOldMovesTheJobToTheNewName(t *testing.T) {
	eachOS(t, func(t *testing.T, _ *[]string) {
		cfg, j := replaceable(t), workingJob(t)
		if done, err := ReplaceOld(cfg, j.ConfigPath); done || err != nil {
			t.Fatalf("no old job: %v, %v", done, err)
		}
		putOldJob(t, delistdName, j)
		if err := os.Remove(j.Exe); err != nil { // the update replaced the program
			t.Fatal(err)
		}
		if done, err := ReplaceOld(cfg, j.ConfigPath); !done || err != nil {
			t.Fatalf("ReplaceOld = %v, %v", done, err)
		}
		if _, ok := oldJob(delistdName); ok || !Installed() {
			t.Error("the job was not moved")
		}
		if done, _ := ReplaceOld(cfg, j.ConfigPath); done {
			t.Error("a second start replaced it again")
		}
	})
}

func TestReplaceOldLeavesAnotherSetupsJobAlone(t *testing.T) {
	eachOS(t, func(t *testing.T, _ *[]string) {
		cfg := replaceable(t)
		putOldJob(t, delistdName, workingJob(t))
		if done, err := ReplaceOld(cfg, filepath.Join(t.TempDir(), "config.yaml")); done || err != nil {
			t.Errorf("ReplaceOld = %v, %v", done, err)
		}
		if _, ok := oldJob(delistdName); !ok {
			t.Error("a job for another config file was removed")
		}
	})
}

func TestReplaceOldKeepsAJobItCannotReplace(t *testing.T) {
	for platform, fail := range map[string]string{"darwin": "bootstrap", "linux": "enable"} {
		fakeOS(t, platform, fail)
		cfg, j := replaceable(t), workingJob(t)
		putOldJob(t, delistdName, j)
		if done, err := ReplaceOld(cfg, j.ConfigPath); done || err == nil {
			t.Errorf("%s: ReplaceOld = %v, %v", platform, done, err)
		}
		if _, ok := oldJob(delistdName); !ok {
			t.Errorf("%s: old job lost", platform)
		}
		if path, _ := unitFile(); exists(path) {
			t.Errorf("%s: the failed new job was left next to the old one", platform)
		}
	}
}

func TestLegacyNeverTriggersOnOtherPlatforms(t *testing.T) {
	fakeOS(t, "windows")
	if LegacyInstalled() {
		t.Error("windows has no OS scheduler to leave an old job in")
	}
}
