// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/spf13/cobra"
)

// healthcheckCmd is what the Docker HEALTHCHECK runs: the distroless image has
// no shell or curl, so the binary asks its own web server.
func healthcheckCmd() *cobra.Command {
	var port int
	var https bool
	cmd := &cobra.Command{
		Use:    "healthcheck",
		Hidden: true, // for container health checks; not part of the stable CLI
		Short:  "Exit 0 if the local web UI answers",
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			scheme := "http"
			if https {
				scheme = "https"
			}
			return checkHealth(cmd.Context(), scheme+"://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		},
	}
	cmd.Flags().IntVarP(&port, "port", "p", 8080, "port the web UI listens on")
	cmd.Flags().BoolVar(&https, "https", false, "the web UI runs with --https")
	return cmd
}

// checkHealth requests /healthz on base and fails unless it answers 200. The
// certificate is not checked: serve makes its own, and base is this machine.
func checkHealth(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // loopback only
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("web UI not reachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("web UI answered %s", resp.Status)
	}
	return nil
}
