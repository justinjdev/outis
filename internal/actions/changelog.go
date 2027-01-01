// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/fsutil"
)

const (
	changeLog      = "assistant-changes.log"
	maxChangeLines = 300
	maxLoggedRunes = 200
)

// AssistantChange is one save by an assistant, a line of assistant-changes.log.
type AssistantChange struct {
	Time    time.Time     `json:"time"`
	By      string        `json:"by"`
	Changes []LoggedValue `json:"changes"`
}

// LoggedValue is a setting before and after. For the person's details it has
// only the name of the field.
type LoggedValue struct {
	Name   string `json:"name"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// LogChange notes what e.By just saved, so the person can look it up. Call it
// after the save and outside Update: both take the config lock. No secret
// reaches it, since an assistant can't change one.
func (e *Env) LogChange(changes []LoggedValue) error {
	if len(changes) == 0 {
		return nil
	}
	changes = slices.Clone(changes)
	for i, c := range changes {
		if c.Name == customTemplate { // can be long and hold the person's details
			changes[i] = LoggedValue{Name: c.Name}
			continue
		}
		changes[i].Before, changes[i].After = shortened(c.Before), shortened(c.After)
	}
	line, err := json.Marshal(AssistantChange{time.Now().UTC().Truncate(time.Second), shortened(e.By), changes})
	if err != nil {
		return err
	}
	release, err := config.Lock(e.ConfigPath)
	if err != nil {
		return err
	}
	defer release()
	lines, err := changeLines(e.DataDir)
	if err != nil {
		return err
	}
	lines = append(lines, line)
	lines = lines[max(0, len(lines)-maxChangeLines):]
	return fsutil.WriteFileAtomic(filepath.Join(e.DataDir, changeLog), append(bytes.Join(lines, []byte("\n")), '\n'), 0o600)
}

func shortened(v string) string {
	if r := []rune(v); len(r) > maxLoggedRunes {
		return string(r[:maxLoggedRunes]) + "…"
	}
	return v
}

// AssistantChanges is what assistants saved, newest first. A line that can't be
// read is left out.
func AssistantChanges(dataDir string) ([]AssistantChange, error) {
	lines, err := changeLines(dataDir)
	var out []AssistantChange
	for _, line := range slices.Backward(lines) {
		var c AssistantChange
		if json.Unmarshal(line, &c) == nil && len(c.Changes) > 0 {
			out = append(out, c)
		}
	}
	return out, err
}

func changeLines(dataDir string) ([][]byte, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, changeLog)) //nolint:gosec // our own file in the data folder
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return slices.DeleteFunc(bytes.Split(b, []byte("\n")), func(l []byte) bool { return len(bytes.TrimSpace(l)) == 0 }), nil
}
