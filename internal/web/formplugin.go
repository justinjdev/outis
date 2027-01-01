// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
)

// What a company's sheet tells the browser plugin in extension/. The plugin
// takes it from the page; there is no other way in.

// formPlace is an address where a company's form may be filled in at once.
type formPlace struct {
	Origin string            `json:"origin"`          // scheme, host and port
	Path   string            `json:"path,omitempty"`  // this path or below; "" is any
	Query  map[string]string `json:"query,omitempty"` // must all be there
	Route  string            `json:"route,omitempty"` // a "#/..." route, this one or below
}

// expectedPlaces is where b's form is. On the company's own domain that is any
// page of its site. Anywhere else other companies may have forms on the same
// host, so it is only that form. It is nil when the page is not encrypted,
// except for a test form on this computer.
func expectedPlaces(b broker.Broker) []formPlace {
	u, err := url.Parse(b.OptOutURL)
	if err != nil || u.Host == "" {
		return nil
	}
	host := strings.ToLower(u.Host)
	if u.Scheme == "http" && IsLoopbackListen(u.Hostname()) {
		return []formPlace{{Origin: "http://" + host}}
	}
	if u.Scheme != "https" {
		return nil
	}

	own := b.Domain()
	name := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	// A website that is the form's own page is a page on a shared portal.
	page := func(raw string) string { return strings.TrimRight(raw, "/") }
	onPortal := strings.Trim(u.Path, "/") != "" && page(b.Website) == page(b.OptOutURL)
	if own == "" || onPortal || name != own && !strings.HasSuffix(name, "."+own) {
		p := formPlace{Origin: "https://" + host, Path: cmp.Or(strings.TrimRight(u.Path, "/"), "/")}
		for k, v := range u.Query() {
			if p.Query == nil {
				p.Query = map[string]string{}
			}
			p.Query[k] = v[0]
		}
		if strings.HasPrefix(u.Fragment, "/") {
			p.Route = u.Fragment
		}
		return []formPlace{p}
	}
	bare := strings.TrimPrefix(host, "www.")
	var places []formPlace
	for _, h := range []string{own, "www." + own, bare, "www." + bare} {
		if p := (formPlace{Origin: "https://" + h}); !slices.ContainsFunc(places, func(q formPlace) bool { return q.Origin == p.Origin }) {
			places = append(places, p)
		}
	}
	return places
}

// formProfile is the person a form request is about: the one it names, so a
// sheet stays with its person when another tab switches, else the active one.
// It answers 400 itself.
func (s *Server) formProfile(w http.ResponseWriter, r *http.Request) (config.NamedProfile, bool) {
	limitFormBody(w, r)
	id := r.FormValue("profile")
	if id == "" {
		return s.activeProfile(r), true
	}
	if cfg := s.getConfig(); cfg != nil {
		for _, p := range cfg.GetProfiles() {
			if p.ID == id {
				return p, true
			}
		}
	}
	http.Error(w, "No such person", http.StatusBadRequest)
	return config.NamedProfile{}, false
}
