// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAssistantChanges(t *testing.T) {
	e := testEnv(t)
	if got, err := AssistantChanges(e.DataDir); got != nil || err != nil {
		t.Errorf("before the first one: %v %v", got, err)
	}
	e.By = "mcp:an app\nwith a line break"
	for i := range maxChangeLines + 5 {
		if i == maxChangeLines { // a line someone broke, which takes a place but is not shown
			f, err := os.OpenFile(filepath.Join(e.DataDir, changeLog), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("{broken\n")
			_ = f.Close()
		}
		if err := e.LogChange([]LoggedValue{{"options.daily_send_limit", fmt.Sprint(i), fmt.Sprint(i + 1)}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := AssistantChanges(e.DataDir)
	if err != nil || len(got) != maxChangeLines-1 {
		t.Fatalf("%d changes, %v", len(got), err)
	}
	if c := got[0]; c.By != e.By || c.Time.IsZero() || c.Changes[0].After != fmt.Sprint(maxChangeLines+5) {
		t.Errorf("newest = %+v", c)
	}
	fi, err := os.Stat(filepath.Join(e.DataDir, changeLog))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}

	if err := e.LogChange([]LoggedValue{{"options.custom_template", "Old text", "New text"}, {"options.excluded_brokers", "", strings.Repeat("x", 5000)}}); err != nil {
		t.Fatal(err)
	}
	got, _ = AssistantChanges(e.DataDir)
	if c := got[0].Changes; c[0] != (LoggedValue{Name: "options.custom_template"}) || len(c[1].After) > 300 {
		t.Errorf("%+v", c)
	}
}
