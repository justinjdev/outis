// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/mcpserver"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/template"
	"github.com/justinjdev/outis/internal/web"
	"github.com/spf13/cobra"
)

func serveCmd() *cobra.Command {
	var port int
	var listen string
	var allowedHosts string
	var opts serveOptions

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the web app",
		Long: `Start the web app, where everything is set up and followed.

It answers only this computer unless you pass --listen, and then it has a login.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServeWith(port, listen, allowedHosts, opts)
		},
	}

	cmd.Flags().IntVarP(&port, "port", "p", 8080, "Port to listen on")
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1", "Interface to bind. Leave it on loopback; with any other address the web UI asks for a password, chosen on the first visit with a one-time code printed here")
	cmd.Flags().StringVar(&allowedHosts, "allowed-hosts", "", "Comma-separated list of allowed Host header values (e.g. '192.168.1.100,unraid.local' or '*' to allow all). Defaults to OUTIS_ALLOWED_HOSTS")
	cmd.Flags().BoolVar(&opts.https, "https", false, "Encrypt with a certificate Outis makes for itself. Each browser warns about it once")
	cmd.Flags().IntVar(&opts.redirectPort, "redirect-port", 0, "With --https, also answer plain HTTP on this port and send visitors to HTTPS (0 is off)")

	return cmd
}

func runServe(port int, listen string) error {
	return runServeWith(port, listen, "", serveOptions{})
}

// lastLetter is how long closing waits for the letter in hand, which has 30
// seconds to go out.
const lastLetter = 40 * time.Second

// serveOptions are serve's settings for a network.
type serveOptions struct {
	https        bool
	redirectPort int
}

func runServeWith(port int, listen string, allowedHostsRaw string, opts serveOptions) error {
	web.Version = version
	configPath := resolveConfigPath()
	var cfg *config.Config
	if _, err := os.Stat(configPath); err == nil {
		cfg, err = config.Load(configPath)
		if err != nil {
			fmt.Printf("⚠️  Config exists but failed to load: %v\n", err)
			fmt.Println("The setup wizard will help you reconfigure.")
			cfg = nil
		} else if err := cfg.Unlock(); errors.Is(err, config.ErrLocked) {
			fmt.Println("🔒 Mail passwords are protected by a passphrase. Open the web UI to unlock.")
		} else if err != nil {
			return err
		}
	}
	if cfg != nil {
		if replaced, err := schedule.ReplaceOld(cfg, configPath); err != nil {
			fmt.Printf("⚠️  The schedule set up under the program's old name could not be updated: %v\n   Set it up again in Settings.\n", err)
		} else if replaced {
			fmt.Println("🗓️  Automatic runs now use the new program name.")
		}
	}

	var brokerOpts config.Options
	if cfg != nil {
		brokerOpts = cfg.Options
	}
	brokerDB, err := broker.LoadList(brokerFile, brokerOpts.BrokerFile, brokerOpts.BrokerList)
	if err != nil {
		return fmt.Errorf("failed to load brokers: %w", err)
	}

	store, err := openHistoryStore(history.DBPathFor(configPath))
	if err != nil {
		return fmt.Errorf("failed to initialize history: %w", err)
	}
	defer func() { _ = store.Close() }()

	tmplEngine, err := template.NewEngine()
	if err != nil {
		return fmt.Errorf("failed to initialize templates: %w", err)
	}
	if err := tmplEngine.UseConfig(cfg); err != nil {
		return fmt.Errorf("custom template: %w", err)
	}

	server, err := web.NewServer(port, cfg, configPath, brokerDB, store, tmplEngine)
	if err != nil {
		return fmt.Errorf("failed to create web server: %w", err)
	}
	server.BrokerOverride = brokerFile
	server.ListenHost = listen
	if allowedHostsRaw == "" {
		allowedHostsRaw = config.AllowedHosts()
	}
	server.AllowedHosts = web.ParseAllowedHosts(allowedHostsRaw)
	server.HTTPS, server.RedirectPort = opts.https, opts.redirectPort
	warnPlainNetwork(os.Stdout, listen, opts.https)

	mcpserver.Version = version
	assistants, linkErr := startLink(mcpserver.Options{
		ConfigPath: configPath, BrokerPath: brokerFile, Store: store, Jobs: server.Jobs(),
		OpenPage: func(page string) (string, bool, error) {
			url, here := server.PageURL(page)
			if url == "" {
				return "", false, fmt.Errorf("outis has no page %q to open", page)
			}
			return url, here && web.ShowPage(url), nil
		},
	})
	if linkErr != nil {
		fmt.Printf("⚠️  AI assistants can't connect to this Outis: %v\n", linkErr)
	}
	server.ClaudeLink = func() error {
		if assistants == nil {
			return linkErr
		}
		return assistants.problem()
	}

	shutdown := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigChan)
	go func() {
		<-sigChan
		signal.Stop(sigChan) // a second one ends Outis at once
		fmt.Println("\nShutting down...")
		shutdown()
	}()

	err = server.Start()
	// Start returns before the last requests are done. Nothing may start a send
	// or write to the history after this.
	if assistants != nil {
		assistants.close()
	}
	shutdown()
	if server.Jobs().AnyActive() || server.Jobs().AnyStopping() {
		fmt.Println("Finishing the letter being sent...")
	}
	if !server.Jobs().Stop(lastLetter) {
		fmt.Println("Stopped waiting for it. Outis notes it as unconfirmed.")
	}
	return err
}

// warnPlainNetwork says what plain HTTP means when others can reach the web UI.
func warnPlainNetwork(w io.Writer, listen string, https bool) {
	if web.IsLoopbackListen(listen) || https {
		return
	}
	_, _ = fmt.Fprintf(w, "⚠️  Listening on %s without encryption. The login protects the web UI, but others on the network could read the password on its way here.\n", listen)
	_, _ = fmt.Fprintln(w, "   Use --https, or keep the port on this computer (docker run -p 127.0.0.1:8080:8080).")
}
