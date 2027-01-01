// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/justinjdev/outis/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

func mcpCmd() *cobra.Command {
	var headless, demo bool
	var chromePath, profile string
	cmd := &cobra.Command{
		Use: "mcp", Short: "Let an AI assistant on this computer work through your tasks (experimental)",
		Long: `Connect an AI assistant to the Outis that runs on this computer. The assistant
starts this command itself. It only passes messages on: the tools run in Outis,
so keep the web app open. What needs your yes is asked in a box in the chat or on
the Automation page. Use --demo to try it on made-up local forms without a
running Outis.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if chromePath != "" && !demo {
				return errors.New("--chrome-path works only with --demo: the running Outis starts Chrome")
			}
			for _, v := range []*string{&cfgFile, &profile} {
				if strings.HasPrefix(*v, "${user_config.") { // an extension setting the app left unfilled
					*v = ""
				}
			}
			mcpserver.Version = version
			// stdout carries the protocol alone: anything else printed there would
			// break the connection
			protocol := os.Stdout
			os.Stdout = os.Stderr
			defer func() { os.Stdout = protocol }()
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if demo {
				return runDemo(ctx, protocol, headless, chromePath)
			}
			fmt.Fprintln(os.Stderr, "Connecting an assistant to the running Outis (experimental). Logs use stderr.")
			return connectAssistant(ctx, os.Stdin, protocol, resolveConfigPath(), linkHello{Profile: profile, Headless: headless})
		},
	}
	cmd.Flags().BoolVar(&headless, "headless", false, "Hide Chrome (visible by default for verification handoff)")
	cmd.Flags().BoolVar(&demo, "demo", false, "Use isolated fake data and local sample forms; never access real email or brokers")
	cmd.Flags().StringVar(&chromePath, "chrome-path", "", "With --demo: path to Chrome or Chromium")
	cmd.Flags().StringVar(&profile, "profile", "", "Profile to work for; needed when there is more than one")
	return cmd
}

func runDemo(ctx context.Context, protocol io.Writer, headless bool, chromePath string) error {
	s, cleanup, err := mcpserver.NewDemo(headless, chromePath)
	if err != nil {
		return err
	}
	defer cleanup()
	defer func() { _ = s.Close() }()
	fmt.Fprintln(os.Stderr, "Outis MCP demo ready. Waiting for a local client; logs use stderr.")
	err = s.MCP.Run(ctx, &mcp.IOTransport{Reader: os.Stdin, Writer: keepOpen{protocol}})
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

const notRunning = "Outis isn't running. Open the Outis app, or start its container, then ask again."

// connectAssistant passes messages between in and out and the Outis that runs on
// configPath's folder, until in ends. It opens no history and sends no mail.
func connectAssistant(ctx context.Context, in io.Reader, out io.Writer, configPath string, hello linkHello) error {
	var tooLong atomic.Bool
	b := &bridge{out: out}
	b.dial = func() (io.ReadWriteCloser, error) {
		conn, err := dialLink(configPath, hello)
		tooLong.Store(errors.Is(err, syscall.EINVAL))
		return conn, err
	}
	b.absent = func() io.ReadWriteCloser {
		s := mcpserver.NewAbsent(func() string {
			if tooLong.Load() {
				return "Outis can't be reached, because the path of its data folder is too long: " + linkPath(configPath)
			}
			return notRunning
		})
		near, far := net.Pipe()
		go func() { _ = s.MCP.Run(ctx, &mcp.IOTransport{Reader: far, Writer: far}) }()
		return near
	}
	return b.run(ctx, in)
}

// keepOpen ignores Close, as the SDK's own stdio transport does with stdout.
type keepOpen struct{ io.Writer }

func (keepOpen) Close() error { return nil }
