// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"fmt"
	"maps"
)

// toolArea is what one tools_*.go file adds besides its tools, so an area can
// grow without touching a shared file.
type toolArea struct {
	outputs     map[string]any                 // tool name to result type
	outputEnums map[string]map[string][]string // as outputEnums
	inputEnums  map[string]map[string][]string // tool name to argument to allowed values
}

var areas = []toolArea{lettersArea, repliesArea, settingsArea, overviewArea}

func registerTools(s *Service) {
	registerLetters(s)
	registerReplies(s)
	registerSettings(s)
	registerOverview(s)
}

// withAreas adds each area's entries and refuses a tool name used twice.
func withAreas[V any](base map[string]V, part func(toolArea) map[string]V) map[string]V {
	all := maps.Clone(base)
	for _, a := range areas {
		for name, v := range part(a) {
			if _, taken := all[name]; taken {
				panic(fmt.Sprintf("tool %s is declared twice", name))
			}
			all[name] = v
		}
	}
	return all
}

var areaInputEnums = withAreas(map[string]map[string][]string{}, func(a toolArea) map[string]map[string][]string { return a.inputEnums })
