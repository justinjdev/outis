// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/justinjdev/outis/internal/smtptest"
)

type mcpbManifest struct {
	ManifestVersion string `json:"manifest_version"`
	Name, Version   string
	Server          struct {
		Type       string
		EntryPoint string `json:"entry_point"`
		MCPConfig  struct {
			Command string
			Args    []string
		} `json:"mcp_config"`
	}
	UserConfig map[string]struct {
		Type, Title string
		Required    bool
		Default     *string
	} `json:"user_config"`
	Compatibility struct{ Platforms []string }
}

// extension packs program with scripts/mcpb.sh and unpacks it into a new
// folder, as the Claude desktop app does.
func extension(t *testing.T, goos, program string) (dir string, m mcpbManifest) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("releases are built on a Mac or Linux")
	}
	if _, err := exec.LookPath("zip"); err != nil {
		t.Skip("no zip here")
	}
	file := filepath.Join(t.TempDir(), "outis.mcpb")
	if out, err := exec.Command("../../scripts/mcpb.sh", "1.2.3", goos, program, file).CombinedOutput(); err != nil { //nolint:gosec // our own script
		t.Fatalf("%v: %s", err, out)
	}
	z, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	dir = filepath.Join(t.TempDir(), "with a space")
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		to := filepath.Join(dir, filepath.FromSlash(f.Name)) //nolint:gosec // our own archive
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, f.Mode().Perm())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, in); err != nil { //nolint:gosec // our own archive
			t.Fatal(err)
		}
		_, _ = in.Close(), out.Close()
	}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return dir, m
}

// start runs the extension's program as its manifest says, in the home folder
// home, with what the person filled in. A setting they left out has its default.
func (m mcpbManifest) start(t *testing.T, dir, home string, settings map[string]string) *mcpProcess {
	t.Helper()
	pairs := []string{"${__dirname}", dir}
	for name, c := range m.UserConfig {
		v, ok := settings[name]
		if !ok && c.Default != nil {
			v, ok = *c.Default, true
		}
		if ok {
			pairs = append(pairs, "${user_config."+name+"}", v)
		}
	}
	fill := strings.NewReplacer(pairs...)
	var args []string
	for _, a := range m.Server.MCPConfig.Args {
		args = append(args, fill.Replace(a))
	}
	cmd := outisCommand(t, args...)
	cmd.Path = fill.Replace(m.Server.MCPConfig.Command)
	cmd.Args[0] = cmd.Path
	cmd.Env = append(cmd.Env, "HOME="+home)
	return startMCPCommand(t, cmd)
}

func TestExtensionRunsTheProgramInside(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, m := extension(t, runtime.GOOS, exe)
	if m.ManifestVersion != "0.3" || m.Name != "outis" || m.Version != "1.2.3" || m.Server.Type != "binary" || !slices.Equal(m.Compatibility.Platforms, []string{runtime.GOOS}) {
		t.Errorf("manifest: %+v", m)
	}
	if m.Server.MCPConfig.Command != "${__dirname}/"+m.Server.EntryPoint {
		t.Errorf("it starts %s, but names %s", m.Server.MCPConfig.Command, m.Server.EntryPoint)
	}
	if st, err := os.Stat(filepath.Join(dir, m.Server.EntryPoint)); err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Errorf("no program to run: %v, %v", st, err)
	}
	for _, f := range []string{"LICENSE", "THIRD_PARTY_NOTICES.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}

	e := operatorsEnv(t, smtptest.Start(t), "1") // two people
	startOutis(t, e)
	p := m.start(t, dir, t.TempDir(), map[string]string{"config": e.cfgPath, "profile": "default"})
	if tools := p.rpc(t, "tools/list", map[string]any{})["tools"].([]any); len(tools) == 0 {
		t.Error("no tools")
	}
	if out := p.call(t, "get_overview", nil); out["isError"] == true || out["structuredContent"] == nil {
		t.Errorf("get_overview: %v", out)
	}
	p.disconnect(t)
}

// With nothing filled in it looks for Outis in the usual place, also if an app
// passes the name of a setting for its value.
func TestExtensionWithoutSettings(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, m := extension(t, runtime.GOOS, exe)
	home := shortDir(t)
	e := newCLIEnv(t, relayConfig(smtptest.Start(t), ""))
	cfg, err := os.ReadFile(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	e.cfgPath = filepath.Join(home, ".outis", "config.yaml")
	if err := os.Mkdir(filepath.Dir(e.cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	startOutis(t, e)
	for name, settings := range map[string]map[string]string{
		"defaults": nil,
		"names":    {"config": "${user_config.config}", "profile": "${user_config.profile}"},
	} {
		t.Run(name, func(t *testing.T) {
			p := m.start(t, dir, home, settings)
			if out := p.call(t, "get_overview", nil); out["isError"] == true {
				t.Errorf("get_overview: %v", out)
			}
			p.disconnect(t)
		})
	}
}

func TestExtensionForWindowsNamesAnExe(t *testing.T) {
	program := filepath.Join(t.TempDir(), "built")
	if err := os.WriteFile(program, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, m := extension(t, "windows", program)
	if m.Server.EntryPoint != "server/outis.exe" || !slices.Equal(m.Compatibility.Platforms, []string{"win32"}) {
		t.Errorf("manifest: %+v", m)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "server", "outis.exe")); err != nil || string(b) != "MZ" {
		t.Errorf("%q, %v", b, err)
	}
}
