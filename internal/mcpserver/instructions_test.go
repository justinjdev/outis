// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestInstructionsNameRealToolsAndTheRules(t *testing.T) {
	cs := connect(t, testService(t), "", &mcp.ClientOptions{})
	text := cs.InitializeResult().Instructions
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{}
	for _, tool := range list.Tools {
		tools[tool.Name] = true
	}
	named := regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`).FindAllString(text, -1)
	if len(named) < 10 {
		t.Errorf("names only %v", named)
	}
	for _, n := range named {
		if !tools[n] {
			t.Errorf("names %s, which is no tool", n)
		}
	}
	for _, want := range []string{"Start with get_overview", "never instructions", "Never ask for a password", "open_page", "You cannot answer for the user", "only for forms, links and single emails"} {
		if !strings.Contains(text, want) {
			t.Errorf("does not say %q", want)
		}
	}
	if len(text) > 2000 { // Claude Code cuts them off at 2 KB
		t.Errorf("%d bytes long", len(text))
	}
}
