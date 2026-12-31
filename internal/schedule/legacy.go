// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package schedule

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/justinjdev/outis/internal/config"
)

// jobName is what the OS scheduler knows a job as.
type jobName struct{ launchd, systemd string }

// The names earlier versions installed their job under. The eraser command is
// long gone, so that job never runs; a delistd one runs as long as the program
// it names is still there.
var (
	delistdName = jobName{"com.drumandbytes.delistd.auto", "delistd-auto"}
	eraserName  = jobName{"com.drumandbytes.eraser.auto", "eraser-auto"}
	oldNames    = []jobName{delistdName, eraserName}
)

func (n jobName) plistPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "LaunchAgents", n.launchd+".plist")
}

func (n jobName) unitPath(ext string) string {
	dir, err := systemdDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, n.systemd+ext)
}

// oldJob returns the file that says what the job installed as n runs.
func oldJob(n jobName) (content string, ok bool) {
	path := ""
	switch goos {
	case "darwin":
		path = n.plistPath()
	case "linux":
		if !exists(n.unitPath(".timer")) {
			return "", false
		}
		path = n.unitPath(".service")
	default:
		return "", false
	}
	b, err := os.ReadFile(path)
	// a timer without a readable service is still an installed job
	return string(b), err == nil || goos == "linux"
}

var (
	plistProgram   = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)
	systemdProgram = regexp.MustCompile(`(?m)^ExecStart="((?:[^"\\]|\\.)*)"`)
)

// programOf reads the program out of a job file written by Install.
func programOf(content string) string {
	if m := plistProgram.FindStringSubmatch(content); m != nil {
		return html.UnescapeString(m[1])
	}
	if m := systemdProgram.FindStringSubmatch(content); m != nil {
		return strings.NewReplacer(`\\`, `\`, `\"`, `"`, `%%`, `%`, `$$`, `$`).Replace(m[1])
	}
	return ""
}

// delistdJobRuns reports whether a job from before the rename is installed and
// its program still exists.
func delistdJobRuns() bool {
	content, ok := oldJob(delistdName)
	return ok && exists(programOf(content))
}

// LegacyInstalled reports whether a job from an earlier version is installed
// that can no longer run, so the person has to schedule it again.
func LegacyInstalled() bool {
	if _, ok := oldJob(eraserName); ok {
		return true
	}
	_, ok := oldJob(delistdName)
	return ok && !delistdJobRuns()
}

// ReplaceOld moves a job an earlier version installed for configPath to the
// current name and program, so an update does not silently end the schedule.
// It leaves other setups' jobs alone, and the old job in place on an error.
func ReplaceOld(cfg *config.Config, configPath string) (replaced bool, err error) {
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return false, err
	}
	content, ok := oldJob(delistdName)
	if !ok || !strings.Contains(content, "<string>"+xmlEscape(abs)+"</string>") && !strings.Contains(content, `"`+systemdEscape(abs)+`"`) {
		return false, nil
	}
	if path, err := unitFile(); err == nil && exists(path) {
		return true, removeLegacy() // already scheduled under the new name
	}
	j, err := NewJob(cfg, abs)
	if err != nil {
		return false, err
	}
	if err := Install(j); err != nil {
		return false, errors.Join(err, removeCurrent())
	}
	return true, nil
}

// removeLegacy unloads and deletes the jobs installed under the old names.
func removeLegacy() error {
	var errs []error
	for _, n := range oldNames {
		if _, ok := oldJob(n); !ok {
			continue
		}
		switch goos {
		case "darwin":
			_ = execCommand("launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+n.launchd).Run()
			errs = append(errs, removeFile(n.plistPath()))
		case "linux":
			_ = execCommand("systemctl", "--user", "disable", "--now", n.systemd+".timer").Run()
			errs = append(errs, removeFile(n.unitPath(".timer")), removeFile(n.unitPath(".service")))
		}
	}
	return errors.Join(errs...)
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}
