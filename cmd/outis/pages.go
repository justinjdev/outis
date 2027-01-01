// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/web"
)

// pagePaths are the only pages an assistant can have opened.
var pagePaths = map[string]string{
	"mail":      "/setup/email", // leads to the details first when there are none
	"approvals": "/automation",
	"unlock":    "/unlock",
	"letters":   "/letters",
	"replies":   "/pipeline",
	"settings":  "/settings",
}

// pages opens Outis's own pages for `outis mcp`: in the web app that is running
// on the same data folder, or else in one it starts, until close.
type pages struct {
	configPath, brokerPath string
	demo                   bool
	show                   func(url string) bool // opens a browser; replaced in tests

	mu      sync.Mutex
	server  *web.Server
	store   *history.Store
	address string // of the web app started here
}

func newPages(configPath, brokerPath string, demo bool) *pages {
	return &pages{configPath: configPath, brokerPath: brokerPath, demo: demo, show: web.ShowPage}
}

// open is mcpserver.Options.OpenPage.
func (p *pages) open(page string) (url string, opened bool, err error) {
	path, ok := pagePaths[page]
	if !ok {
		return "", false, fmt.Errorf("outis has no page %q to open", page)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	address := p.address
	// Another Outis can't unlock this one: the passphrase stays in the process
	// it was typed into.
	if address == "" && !p.locked() {
		address = web.RunningAt(filepath.Dir(p.configPath))
	}
	if address == "" {
		if address, err = p.start(); err != nil {
			return "", false, err
		}
	}
	url = address + path
	return url, p.show(url), nil
}

func (p *pages) locked() bool {
	cfg, err := config.LoadWithoutPasswords(p.configPath)
	return err == nil && cfg.PassphraseProtected && !config.PassphraseUnlocked()
}

func (p *pages) start() (address string, err error) {
	store, err := openHistoryStore(history.DBPathFor(p.configPath))
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = store.Close()
		}
	}()
	e, err := actions.Load(p.configPath, p.brokerPath, store, "web")
	if err != nil {
		return "", err
	}
	server, err := web.NewServer(0, e.Cfg, p.configPath, e.Brokers, store, e.Engine)
	if err != nil {
		return "", err
	}
	web.Version = version
	server.BrokerOverride = p.brokerPath
	if p.demo {
		server.StayDemo()
	}
	// its request log goes to stdout, where only the assistant's protocol may go
	middleware.DefaultLogger = func(next http.Handler) http.Handler { return next }
	if address, err = server.StartLocal(); err != nil {
		return "", err
	}
	p.server, p.store, p.address = server, store, address
	return address, nil
}

// close stops the web app started here. It lets a letter that is being sent
// finish, for longer than one may take.
func (p *pages) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p.server.StopLocal(ctx)
	_ = p.store.Close()
	p.server, p.store, p.address = nil, nil, ""
}
