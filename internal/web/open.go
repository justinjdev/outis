// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"os"
	"os/exec"
	"runtime"

	"github.com/justinjdev/outis/internal/env"
)

// noBrowserEnv (OUTIS_NO_BROWSER) stops serve opening a browser. Scripts that run it with a throwaway
// HOME must set it: a browser started from there inherits that HOME, cannot find its
// Keychain key on macOS and can lose every login in the real profile.
const noBrowserEnv = "NO_BROWSER"

// OpenBrowser opens url in the default browser. Tests replace it.
//
//nolint:gosec // fixed opener per OS; the URL is our own listen address
var OpenBrowser = func(url string) {
	if name, args := browserCommand(runtime.GOOS, url); name != "" {
		start(exec.Command(name, args...))
	}
}

// start runs cmd on its own and collects it when it ends, so that no finished
// process stays listed while Outis runs.
func start(cmd *exec.Cmd) {
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// pagePaths are the only pages an assistant can have opened.
var pagePaths = map[string]string{
	"mail":      "/setup/email", // leads to the details first when there are none
	"approvals": "/automation",
	"unlock":    "/unlock",
	"letters":   "/letters",
	"replies":   "/pipeline",
	"settings":  "/settings",
}

// PageURL is the address of one of the pages open_page names, or "". here says
// that a browser on this computer certainly reaches it: a server for a network
// is often in a container, and its address is then for the person to judge.
func (s *Server) PageURL(page string) (url string, here bool) {
	path, ok := pagePaths[page]
	if !ok {
		return "", false
	}
	return s.address() + path, IsLoopbackListen(s.ListenHost)
}

// ShowPage opens one of our own addresses in the default browser, and reports
// false where there is none to open.
func ShowPage(url string) bool {
	name, _ := browserCommand(runtime.GOOS, url)
	if name == "" {
		return false
	}
	if _, err := exec.LookPath(name); err != nil {
		return false
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false // a server: xdg-open would fail unseen
	}
	OpenBrowser(url)
	return true
}

// browserCommand is the command line that opens url on goos, or "" where
// there is none or noBrowserEnv is set.
func browserCommand(goos, url string) (string, []string) {
	if env.Get(noBrowserEnv) != "" {
		return "", nil
	}
	switch goos {
	case "darwin":
		return "open", []string{url}
	case "linux":
		return "xdg-open", []string{url}
	case "windows":
		return "cmd", []string{"/c", "start", url}
	}
	return "", nil
}
