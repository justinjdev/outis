// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/broker"
)

func TestDemoFormsAreServedAndListed(t *testing.T) {
	s, cleanup, err := NewDemo(true, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	defer func() { _ = os.RemoveAll(filepath.Dir(s.opts.ConfigPath)) }()
	defer func() { _ = s.Close() }()

	db, err := broker.LoadFromFile(s.opts.BrokerPath)
	if err != nil {
		t.Fatal(err)
	}
	names := demoFormNames()
	if len(names) != 16 {
		t.Errorf("%d forms: %v", len(names), names)
	}
	if s.demo.other == s.demo.origin {
		t.Error("the second address is the first one")
	}
	for _, name := range names {
		b := db.FindByID("demo-" + name)
		if b == nil || b.OptOutURL != s.demo.origin+"/forms/"+name {
			t.Errorf("%s is listed as %+v", name, b)
		}
		for _, origin := range []string{s.demo.origin, s.demo.other} {
			res, err := http.Get(origin + "/forms/" + name) //nolint:noctx // a local test page
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "This is a local test") || strings.Contains(string(body), "{{") {
				t.Errorf("%s/forms/%s: %d %s", origin, name, res.StatusCode, body)
			}
		}
	}
	if tasks, err := s.listTasks(context.Background(), listInput{}); err != nil || tasks["total"] != 5 {
		t.Errorf("the assistant's tasks changed: %+v, %v", tasks, err)
	}
}
