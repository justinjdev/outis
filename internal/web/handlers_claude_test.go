// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/config"
)

// claudeCardOf is the text of the card on the Settings page, as a person reads it.
func claudeCardOf(t *testing.T, s *Server) (text, markup string) {
	t.Helper()
	p := page(t, s, "/settings")
	_, markup, ok := strings.Cut(p, `id="claude"`)
	if !ok {
		t.Fatal("no Claude card in Settings")
	}
	markup, _, _ = strings.Cut(markup, `class="card p-6"`)
	text = html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(markup, " "))
	return strings.Join(strings.Fields(text), " "), markup
}

// claudeServer is a server with one profile, on a made-up Mac.
func claudeServer(t *testing.T) *Server {
	t.Helper()
	cfg := testConfig("default")
	s := newTestServer(t, cfg)
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	s.claudeHost = func() claudeHost {
		return claudeHost{program: "/Applications/Outis.app/outis", defaultConfig: s.configPath, goos: "darwin", goarch: "arm64"}
	}
	s.ClaudeLink = func() error { return nil }
	return s
}

func wants(t *testing.T, text string, yes []string, no []string) {
	t.Helper()
	for _, w := range yes {
		if !strings.Contains(text, w) {
			t.Errorf("the card does not say %q:\n%s", w, text)
		}
	}
	for _, w := range no {
		if strings.Contains(text, w) {
			t.Errorf("the card says %q:\n%s", w, text)
		}
	}
}

func TestClaudeCardOnThisComputer(t *testing.T) {
	s := claudeServer(t)
	text, markup := claudeCardOf(t, s)
	wants(t, text, []string{
		"claude mcp add --scope user outis -- /Applications/Outis.app/outis mcp",
		"ready for Claude", "Outis must be running", "goes to Anthropic under your own Claude account",
		"can’t send anything without your yes", "answer such questions by itself, you give that up",
		"outis_darwin_arm64.mcpb from the newest release",
	}, []string{"--config", "--profile", "docker", "Proxmox", "can’t connect"})
	wants(t, markup, []string{`translate="no" lang="en"`, `data-value="claude mcp add --scope user outis -- /Applications/Outis.app/outis mcp"`}, []string{"style="})
}

func TestClaudeCardNamesAnotherConfigAndTheProfile(t *testing.T) {
	s := claudeServer(t)
	cfg := testConfig("default", "spouse")
	s.config.Store(cfg)
	if err := config.Save(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	s.claudeHost = func() claudeHost {
		return claudeHost{program: "/opt/outis", defaultConfig: "/home/pat/.outis/config.yaml", goos: "linux", goarch: "amd64"}
	}
	text, _ := claudeCardOf(t, s)
	wants(t, text, []string{"/opt/outis --config " + shellQuote("linux", s.configPath) + " mcp --profile default"}, nil)
}

func TestClaudeCardLinksTheExtensionOfItsOwnRelease(t *testing.T) {
	s := claudeServer(t)
	old := Version
	t.Cleanup(func() { Version = old })
	Version = "0.4.0"
	text, markup := claudeCardOf(t, s)
	wants(t, markup, []string{`href="https://github.com/justinjdev/outis/releases/download/outis-v0.4.0/outis_darwin_arm64.mcpb"`}, nil)
	wants(t, text, []string{"double-click"}, []string{"newest release"})
	for _, v := range []string{"dev", "0.4.0-3-gabc", "", "../../x"} {
		Version = v
		if _, markup := claudeCardOf(t, s); strings.Contains(markup, "/releases/download/") {
			t.Errorf("version %q links a file no release has", v)
		}
	}
}

func TestClaudeCardInAContainerOrOnANetwork(t *testing.T) {
	const here, docker, proxmox = "-- /opt/outis/outis mcp", "-- docker exec -i <container> outis mcp", "Proxmox section"
	const ssh, sshRoot = "-- ssh -T <user>@<server> '/opt/outis/outis mcp'", "-- ssh -T root@<server> '/usr/local/bin/outis mcp'"
	for _, tc := range []struct {
		name              string
		container, docker bool
		installed         bool // by scripts/install.sh
		listen            string
		yes, no           []string
	}{
		{"a container", true, false, false, "0.0.0.0", []string{docker, proxmox}, []string{here, ".mcpb", "ssh"}},
		{"a container that listens on itself only", true, false, false, "127.0.0.1", []string{docker, proxmox}, []string{here}},
		{"surely Docker", true, true, false, "0.0.0.0", []string{docker}, []string{here, proxmox, "ssh"}},
		{"a server from install.sh, in Proxmox or not", true, false, true, "0.0.0.0", []string{proxmox, sshRoot, "on a server"}, []string{here, docker, "runs in a container"}},
		{"a network", false, false, false, "0.0.0.0", []string{here, docker, proxmox, ssh}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := claudeServer(t)
			s.ListenHost = tc.listen
			s.claudeHost = func() claudeHost {
				return claudeHost{program: "/opt/outis/outis", defaultConfig: s.configPath, goos: "linux", goarch: "amd64", container: tc.container, docker: tc.docker, installed: tc.installed}
			}
			text, _ := claudeCardOf(t, s)
			wants(t, text, tc.yes, tc.no)
		})
	}
}

func TestClaudeCardSaysWhyTheConnectionIsClosed(t *testing.T) {
	s := claudeServer(t)
	s.ClaudeLink = func() error { return errors.New("the path is too long") }
	text, _ := claudeCardOf(t, s)
	wants(t, text, []string{"Claude can’t connect to this Outis: the path is too long"}, []string{"ready for Claude"})
	s.ClaudeLink = nil
	text, _ = claudeCardOf(t, s)
	wants(t, text, []string{"Claude can’t connect to this Outis"}, []string{"ready for Claude"})
}

func TestShellQuote(t *testing.T) {
	for _, tc := range []struct{ goos, in, want string }{
		{"darwin", "/Applications/Outis.app/Contents/Resources/outis", "/Applications/Outis.app/Contents/Resources/outis"},
		{"darwin", "/Users/pat/My Apps/outis", `'/Users/pat/My Apps/outis'`},
		{"linux", "/home/pat/it's $HOME/outis", `'/home/pat/it'\''s $HOME/outis'`},
		{"linux", "", "''"},
		{"windows", `C:\outis\outis.exe`, `C:\outis\outis.exe`},
		{"windows", `C:\Program Files (x86)\Pat & Co\outis.exe`, `'C:\Program Files (x86)\Pat & Co\outis.exe'`},
		{"windows", `C:\a$b %TEMP% o'c\outis.exe`, `'C:\a$b %TEMP% o''c\outis.exe'`},
	} {
		if got := shellQuote(tc.goos, tc.in); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.goos, tc.in, got, tc.want)
		}
	}
}

func TestThisClaudeHost(t *testing.T) {
	t.Setenv(config.ContainerEnv, "")
	h := thisClaudeHost()
	exe, err := os.Executable()
	if err != nil || h.program != exe || !filepath.IsAbs(h.program) || h.defaultConfig != config.DefaultConfigPath() {
		t.Errorf("%+v, %v", h, err)
	}
	t.Setenv(config.ContainerEnv, "1")
	if !thisClaudeHost().container {
		t.Error("misses the container")
	}
}
