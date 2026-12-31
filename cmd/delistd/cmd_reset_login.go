// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"path/filepath"

	"github.com/drumandbytes/delistd/internal/web"
	"github.com/spf13/cobra"
)

func resetLoginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reset-login",
		Short: "Forget the web UI's password and print a code for choosing a new one",
		Long: `Forget the password of a web UI that runs on a network ('serve --listen') and
print a one-time code. Open the web UI and enter the code to choose a new
password. Every device is logged out at once; a running server needs no restart.
Your profile, history and mail settings stay as they are.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			code, err := web.ResetLogin(filepath.Dir(resolveConfigPath()))
			if err != nil {
				return fmt.Errorf("could not reset the login: %w", err)
			}
			fmt.Printf("One-time code for choosing a password: %s\n", code)
			return nil
		},
	}
}
