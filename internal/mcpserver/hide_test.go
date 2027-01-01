// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
)

// The Turkish letter prints the ID number. Claude sees the letter without it.
func TestNoToolReturnsAnIDNumber(t *testing.T) {
	s := testService(t)
	const id, spaced = "12345678950", "AB 123 4567"
	if err := config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		p := &c.Profiles[0]
		p.Country, p.NationalID, c.Options.Template = "TR", id, "kvkk"
		c.Profiles[1].NationalID = spaced
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, s, "", nil)
	out, problem := callTool(t, cs, "prepare_batch", map[string]any{"broker_ids": []string{"one"}})
	b, _ := json.Marshal(out)
	if problem != "" || strings.Contains(string(b), id) || !strings.Contains(string(b), hiddenID) {
		t.Errorf("%s %s", problem, b)
	}
	if page, err := s.store.PendingBatchApprovals(); err != nil || len(page) != 1 || !strings.Contains(page[0].Preview, id) {
		t.Errorf("the person must see the letter as it goes out: %+v, %v", page, err)
	}

	res, kept, err := s.hideIDs(nil, map[string]any{"list": []any{map[string]string{"text": "a \"" + spaced + "\" and AB1234567"}}, "count": 12345}, errors.New("no "+id))
	b, _ = json.Marshal(kept)
	if res != nil || strings.Contains(string(b), "123 4567") || strings.Contains(string(b), "AB1234567") || !strings.Contains(string(b), `"count":12345`) || strings.Contains(err.Error(), id) {
		t.Errorf("%s, %v", b, err)
	}
}
