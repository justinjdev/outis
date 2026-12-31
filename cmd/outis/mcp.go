// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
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
		Long: `Start a local MCP server on the same settings and history as the web app.
Batches and retries start only after you approve them on the Automation page of
the web app. Chrome or Chromium is needed for browser actions. Use --demo to try
it on made-up local forms.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			mcpserver.Version = version
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			var s *mcpserver.Service
			var cleanup func()
			var err error
			if demo {
				s, cleanup, err = mcpserver.NewDemo(headless, chromePath)
			} else {
				s, err = mcpserver.New(mcpserver.Options{ConfigPath: resolveConfigPath(), BrokerPath: brokerFile, ProfileID: profile, Headless: headless, ChromePath: chromePath})
			}
			if err != nil {
				return err
			}
			if cleanup != nil {
				defer cleanup()
			}
			defer func() { _ = s.Close() }()
			fmt.Fprintln(os.Stderr, "Outis MCP (experimental) ready. Waiting for a local client; logs use stderr.")
			err = s.MCP.Run(ctx, &mcp.StdioTransport{})
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&headless, "headless", false, "Hide Chrome (visible by default for verification handoff)")
	cmd.Flags().BoolVar(&demo, "demo", false, "Use isolated fake data and local sample forms; never access real email or brokers")
	cmd.Flags().StringVar(&chromePath, "chrome-path", "", "Optional path to Chrome/Chromium")
	cmd.Flags().StringVar(&profile, "profile", "", "Profile to work for; needed when there is more than one")
	return cmd
}
