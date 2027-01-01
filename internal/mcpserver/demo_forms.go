// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"embed"
	"net/http"
	"path"
	"strings"
)

// Opt-out forms with the traps real ones have, for trying the browser plugin in
// extension/. They are companies on the demo's Forms page, not tasks.
//
//go:embed demoforms/*.html
var demoForms embed.FS

func demoFormNames() []string {
	files, _ := demoForms.ReadDir("demoforms") // embedded, so it is there
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, strings.TrimSuffix(f.Name(), ".html"))
	}
	return names
}

// handleDemoForm serves one form. other is the demo's second address, for a
// form that is in a frame or behind a link on another site.
func handleDemoForm(write func(http.ResponseWriter, string), other string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := demoForms.ReadFile(path.Join("demoforms", r.PathValue("name")+".html"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		write(w, strings.ReplaceAll(string(body), "{{other}}", other))
	}
}
