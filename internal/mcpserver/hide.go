// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/justinjdev/outis/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const hiddenID = "[ID number, hidden from the assistant]"

// hideIDs takes everyone's ID number out of what a tool returns. Some letters
// print it and a company's reply can quote it, so this is done for every tool,
// in one place. A screenshot can still show one.
func (s *Service) hideIDs(res *mcp.CallToolResult, out map[string]any, err error) (*mcp.CallToolResult, map[string]any, error) {
	cfg, loadErr := config.Load(s.opts.ConfigPath)
	if loadErr != nil { // nothing could have read one either, but a letter kept from before may hold it
		if s.active == nil {
			return res, out, err
		}
		cfg = s.active.Config
	}
	var pairs, inJSON []string
	for _, p := range cfg.GetProfiles() {
		id := strings.TrimSpace(p.NationalID)
		for _, v := range []string{id, strings.Join(strings.Fields(id), "")} {
			if len(v) > 3 {
				quoted, _ := json.Marshal(v)
				pairs = append(pairs, v, hiddenID)
				inJSON = append(inJSON, string(quoted[1:len(quoted)-1]), hiddenID)
			}
		}
	}
	if pairs == nil {
		return res, out, err
	}
	text, data := strings.NewReplacer(pairs...), strings.NewReplacer(inJSON...)
	if err != nil {
		if said := text.Replace(err.Error()); said != err.Error() {
			err = errors.New(said)
		}
	}
	if res != nil {
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				t.Text = data.Replace(t.Text)
			}
		}
	}
	if out == nil {
		return res, out, err
	}
	b, encErr := json.Marshal(out)
	if encErr != nil {
		return nil, nil, fmt.Errorf("encode the result: %w", encErr)
	}
	clean := data.Replace(string(b))
	if clean == string(b) {
		return res, out, err
	}
	var hidden map[string]any
	if encErr := json.Unmarshal([]byte(clean), &hidden); encErr != nil {
		return nil, nil, errors.New("the result was held back, because an ID number could not be taken out of it")
	}
	return res, hidden, err
}
