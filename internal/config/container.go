// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import "github.com/justinjdev/outis/internal/env"

// The variables below are read through package env, so the DELISTD_ names an
// older install sets still count.

// ContainerEnv is set to "1" by a container image. It tells Outis it has no
// launchd/systemd to install a schedule into (the web UI hides that option)
// and no local Chrome, so a browser failure points at ChromeURLEnv instead of
// a missing executable.
const ContainerEnv = "OUTIS_CONTAINER"

// ChromeURLEnv names a Chrome DevTools endpoint (http://chrome:9222 or a ws://
// URL) to attach to instead of launching a local Chrome. Works on a desktop
// too, e.g. to drive a Chrome you started with --remote-debugging-port.
const ChromeURLEnv = "OUTIS_CHROME_URL"

// AllowedHostsEnv is a comma-separated list of Host header values permitted
// by the web UI (e.g. "192.168.1.100,unraid.local" or "*" to allow any).
const AllowedHostsEnv = "OUTIS_ALLOWED_HOSTS"

// InContainer reports whether we run in a container image.
func InContainer() bool { return env.Get("CONTAINER") == "1" }

// ChromeURL is the value of ChromeURLEnv.
func ChromeURL() string { return env.Get("CHROME_URL") }

// AllowedHosts is the raw value of AllowedHostsEnv.
func AllowedHosts() string { return env.Get("ALLOWED_HOSTS") }
