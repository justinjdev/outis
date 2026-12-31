// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/justinjdev/outis/internal/config"
	"github.com/spf13/cobra"
)

var (
	cfgFile    string
	brokerFile string
)

// version is overridden at release time via -ldflags "-X main.version=...".
var version = "dev"

// resolveConfigPath is --config, else the default location.
func resolveConfigPath() string {
	return cmp.Or(cfgFile, config.DefaultConfigPath())
}

// newRootCmd builds the program; each call binds the flag globals afresh, so
// tests can run it several times in one process.
func newRootCmd() *cobra.Command {
	rootCmd := &cobra.Command{
		Use:     "outis",
		Version: version,
		Short:   "Outis asks data brokers to delete what they hold about you",
		Long: `Outis asks data brokers to delete what they hold about you, by email from your
own account. Everything is done in the web app: run outis with no arguments to
open it. The commands below are for schedulers, servers and AI assistants.`,
		// main prints the error once; cobra's copy and usage dump would land in auto.log
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		// Bare `outis` (e.g. double-clicking the program) opens the web app.
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBare(serveFn, runtime.GOOS, os.Stdin, os.Stderr)
		},
	}
	// So a standalone binary (no LICENSE file alongside it) still points at
	// the MIT terms it ships under.
	rootCmd.SetVersionTemplate("outis {{.Version}}\nMIT licensed - https://github.com/justinjdev/outis/blob/outis/LICENSE\n")

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is config.yaml in Outis's data folder)")
	rootCmd.PersistentFlags().StringVar(&brokerFile, "brokers", "", "broker list file (default: the list downloaded from Settings, else the one built in)")

	rootCmd.AddCommand(serveCmd(), autoCmd(), mcpCmd(), resetLoginCmd(), healthcheckCmd())
	return rootCmd
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// serveFn starts the web app; tests replace it.
var serveFn = runServe

// runBare is the no-argument launch. On Windows a startup error waits for
// Enter, because a double-clicked console closes at once.
func runBare(serve func(port int, listen string) error, goos string, in io.Reader, errOut io.Writer) error {
	// the bare launch has no --listen: always loopback
	err := serve(8080, "127.0.0.1")
	if err != nil && goos == "windows" {
		_, _ = fmt.Fprintln(errOut, "Outis could not start:", err)
		_, _ = fmt.Fprint(errOut, "Press Enter to close.")
		_, _ = bufio.NewReader(in).ReadString('\n')
	}
	return err
}
