// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/justinjdev/outis/internal/config"
)

const releasesURL = "https://github.com/justinjdev/outis/releases"

// claudeHost is where this Outis runs, as far as it can tell.
type claudeHost struct {
	program, defaultConfig string
	goos, goarch           string
	container, docker      bool // docker: surely Docker, not another kind
}

func thisClaudeHost() claudeHost {
	h := claudeHost{defaultConfig: config.DefaultConfigPath(), goos: runtime.GOOS, goarch: runtime.GOARCH}
	if exe, err := os.Executable(); err == nil {
		h.program = exe
	}
	_, err := os.Stat("/.dockerenv")
	h.docker = err == nil
	_, err = os.Stat("/run/.containerenv") // Podman's
	h.container = h.docker || err == nil || config.InContainer()
	return h
}

// claudeCard is the "Use Outis from Claude" card in Settings.
type claudeCard struct {
	Problem         string // why Claude can't connect; empty when it can
	Here            bool   // the person may sit at the computer Outis runs on
	Away            bool   // or at another one, or Outis is in a container
	Container       bool
	Docker          bool
	Line            string // for Claude Code on the same computer
	DockerLine      string
	File, FileURL   string // the extension of this release; empty for a development build
	ReleasesURL     string
	Config, Profile string // what the extension's settings need; empty when nothing
}

var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func (s *Server) claudeCard(cfg *config.Config, p config.NamedProfile) claudeCard {
	h := s.claudeHost()
	c := claudeCard{
		Here: !h.container, Away: h.container || !IsLoopbackListen(s.ListenHost),
		Container: h.container, Docker: h.docker, ReleasesURL: releasesURL,
	}
	err := errors.New("it was started without the connection")
	if s.ClaudeLink != nil {
		err = s.ClaudeLink()
	}
	if err != nil {
		c.Problem = strings.TrimSuffix(err.Error(), ".")
	}

	var args []string
	if path, err := filepath.Abs(s.configPath); err == nil && s.configPath != "" && path != h.defaultConfig {
		c.Config = path
		args = append(args, "--config", path)
	}
	args = append(args, "mcp")
	if cfg != nil && len(cfg.GetProfiles()) > 1 { // the tools don't guess whose data to use
		c.Profile = p.ID
		args = append(args, "--profile", p.ID)
	}
	const add = "claude mcp add --scope user outis -- "
	if h.program != "" {
		c.Line = add + shellLine(h.goos, append([]string{h.program}, args...)...)
	}
	c.DockerLine = add + "docker exec -i <container> outis " + shellLine(h.goos, args...)
	if releaseVersion.MatchString(Version) {
		c.File = "outis_" + h.goos + "_" + h.goarch + ".mcpb"
		c.FileURL = releasesURL + "/download/outis-v" + Version + "/" + c.File
	}
	return c
}

func shellLine(goos string, args ...string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(goos, a)
	}
	return strings.Join(quoted, " ")
}

var (
	plainArg        = regexp.MustCompile(`^[A-Za-z0-9_@%+:,./-]+$`)
	plainArgWindows = regexp.MustCompile(`^[A-Za-z0-9_:,.\\/-]+$`)
)

// shellQuote writes arg as one word for the shell of goos. On Windows that is
// for both cmd and PowerShell, which share only double quotes.
func shellQuote(goos, arg string) string {
	switch {
	case goos == "windows" && plainArgWindows.MatchString(arg), goos != "windows" && plainArg.MatchString(arg):
		return arg
	case goos == "windows":
		return `"` + arg + `"`
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}
