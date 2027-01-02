// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/datadir"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/release"
	"github.com/justinjdev/outis/internal/schedule"
	emailtmpl "github.com/justinjdev/outis/internal/template"
)

const (
	defaultRateLimit  = 30
	defaultRateWindow = time.Minute
	defaultSessionTTL = 30 * time.Minute
)

// Version is the build version shown in the footer. main sets it from its
// -ldflags value at startup; it stays "dev" otherwise.
var Version = "dev"

// Server is the local web UI.
type Server struct {
	// Settings the caller sets after NewServer.
	BrokerOverride string   // serve's --brokers, so a reload resolves the list as startup did
	ListenHost     string   // serve's --listen; empty binds 127.0.0.1, anything else is for containers
	HTTPS          bool     // serve's --https: encrypt with a certificate of its own (https.go)
	RedirectPort   int      // serve's --redirect-port: plain HTTP here leads to HTTPS; 0 is off
	AllowedHosts   []string // serve's --allowed-hosts / OUTIS_ALLOWED_HOSTS; "*" allows any Host
	// ClaudeLink says why assistants can't connect to this Outis, nil when they can.
	ClaudeLink func() error

	// State shared with the handlers. config and brokerDB are swapped whole,
	// so read them through getConfig and brokers.
	config       atomic.Pointer[config.Config]
	brokerDB     atomic.Pointer[broker.BrokerDatabase]
	configPath   string
	dataDir      string // the config directory: schedule lock and state live here
	reloadMu     sync.Mutex
	cfgMu        sync.Mutex // one config read-modify-write at a time (lockConfig)
	cfgStamp     string     // version of config.yaml the current config came from (guarded by reloadMu)
	historyStore *history.Store
	tmplEngine   *emailtmpl.Engine
	templates    map[string]*template.Template
	sessions     *SessionStore
	rateLimiter  *RateLimiter
	unlockLimit  *RateLimiter // wrong passphrases from all clients together: behind a proxy every client shares one address
	jobManager   *JobManager
	port         int
	login        *login // nil when only this computer can reach the web UI

	brokerUpdateURL string // broker.DefaultUpdateURL; tests point it at a local server
	releaseURL      string // release.LatestURL; likewise

	// Lifecycle, guarded by lifeMu.
	lifeMu        sync.Mutex
	httpServer    *http.Server
	redirecter    *http.Server
	stopScheduler context.CancelFunc
	shutDown      bool
	connState     func(net.Conn, http.ConnState)                   // tests wait with it until every connection ended
	listen        func(network, addr string) (net.Listener, error) // net.Listen, unless a test hands over open ports

	// The in-app scheduler (scheduler.go). The OS hooks are fields so tests
	// never touch the real launchd or systemd.
	cycleMu      sync.Mutex
	cycleRunning bool
	osInstalled  func() bool
	installOS    func(schedule.Job) error
	removeOS     func() error

	newAsker   func(key string) aireply.Asker // replaced in tests
	claudeHost func() claudeHost              // likewise
}

// NewServer wires a server around an already loaded config, broker list,
// history store and template engine. configPath is empty only in tests.
func NewServer(port int, cfg *config.Config, configPath string, brokerDB *broker.BrokerDatabase, store *history.Store, engine *emailtmpl.Engine) (*Server, error) {
	pages, err := loadTemplates()
	if err != nil {
		return nil, fmt.Errorf("failed to parse templates: %w", err)
	}

	s := &Server{
		configPath:      configPath,
		dataDir:         dataDirFor(configPath),
		historyStore:    store,
		tmplEngine:      engine,
		templates:       pages,
		sessions:        NewSessionStore(defaultSessionTTL),
		rateLimiter:     NewRateLimiter(defaultRateLimit, defaultRateWindow),
		unlockLimit:     NewRateLimiter(20, time.Minute),
		jobManager:      NewJobManager(),
		port:            port,
		brokerUpdateURL: broker.DefaultUpdateURL,
		releaseURL:      release.LatestURL,
		osInstalled:     schedule.Installed,
		installOS:       schedule.Install,
		removeOS:        schedule.Remove,
		newAsker:        func(key string) aireply.Asker { return aireply.NewClaude(key) },
		claudeHost:      thisClaudeHost,
	}
	s.config.Store(cfg)
	s.brokerDB.Store(brokerDB)

	if configPath != "" {
		// "none" (no file yet) differs from every real stamp, so a config.yaml
		// the CLI creates later is picked up.
		if s.cfgStamp = fileStamp(configPath); s.cfgStamp == "" {
			s.cfgStamp = "none"
		}
		removeStaleJobFiles(s.dataDir)
	}
	return s, nil
}

// dataDirFor is the config's directory, or the default data directory when
// there is no config path (tests).
func dataDirFor(configPath string) string {
	if configPath != "" {
		return filepath.Dir(configPath)
	}
	home, _ := os.UserHomeDir()
	return datadir.Of(home)
}

// removeStaleJobFiles drops the files paused send jobs were once saved to for
// resuming after a restart; nothing writes or reads them any more.
func removeStaleJobFiles(dir string) {
	stale, _ := filepath.Glob(filepath.Join(dir, "pending_job*.json"))
	for _, f := range stale {
		_ = os.Remove(f)
	}
}

// brokers is the current broker list.
func (s *Server) brokers() *broker.BrokerDatabase { return s.brokerDB.Load() }

// getConfig is the current config. Settings handlers write it while other
// handlers and the send job read it, so writers load, copy, mutate and store.
func (s *Server) getConfig() *config.Config { return s.config.Load() }

// Jobs holds the sends that are running, for whoever else starts some here. Stop
// it once Shutdown returned and before closing the history.
func (s *Server) Jobs() *JobManager { return s.jobManager }

// Start serves until Shutdown. It returns at once if Shutdown already ran.
func (s *Server) Start() error {
	code := ""
	if !IsLoopbackListen(s.ListenHost) { // others can reach it: no login, no server
		var err error
		if code, err = s.enableLogin(); err != nil {
			return fmt.Errorf("the web UI needs a login on a network: %w", err)
		}
	}
	router := s.setupRouter()

	s.lifeMu.Lock()
	if s.shutDown {
		s.lifeMu.Unlock()
		return nil
	}
	srv := &http.Server{
		Addr:         listenAddr(s.ListenHost, s.port),
		Handler:      router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
		ConnState:    s.connState,
	}
	if s.HTTPS {
		conf, err := s.tlsConfig()
		if err != nil {
			s.lifeMu.Unlock()
			return fmt.Errorf("could not make a certificate: %w", err)
		}
		srv.TLSConfig = conf
		if s.RedirectPort > 0 {
			s.redirecter = &http.Server{
				Addr: listenAddr(s.ListenHost, s.RedirectPort), Handler: s.redirectToHTTPS(),
				ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, ConnState: s.connState,
			}
		}
	}
	s.httpServer = srv
	redirecter := s.redirecter
	schedCtx, stopSched := context.WithCancel(context.Background())
	s.stopScheduler = stopSched
	s.lifeMu.Unlock()

	// Listen before opening the browser, so there is a server to load.
	listen := s.listen
	if listen == nil {
		listen = net.Listen
	}
	ln, err := listen("tcp", srv.Addr)
	if err != nil {
		stopSched()
		return fmt.Errorf("server error: %w", err)
	}

	if redirecter != nil {
		plain, err := listen("tcp", redirecter.Addr)
		if err != nil {
			stopSched()
			_ = ln.Close()
			return fmt.Errorf("server error: %w", err)
		}
		go func() { _ = redirecter.Serve(plain) }()
	}

	go s.runScheduler(schedCtx)
	go s.runUpdateChecks(schedCtx)
	if IsLoopbackListen(s.ListenHost) { // a non-loopback bind is a container: no browser there
		go OpenBrowser(s.address())
	}
	fmt.Printf("Starting Outis web UI at %s\n", s.address())
	if code != "" {
		fmt.Printf("One-time code for choosing a password: %s\n", code)
	}
	fmt.Println("Press Ctrl+C to stop")

	serve := srv.Serve
	if s.HTTPS {
		serve = func(ln net.Listener) error { return srv.ServeTLS(ln, "", "") }
	}
	if err := serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("server error: %w", err)
	}
	return nil
}

// Shutdown stops the scheduler and the server. Called before Start, it makes
// Start return immediately.
func (s *Server) Shutdown(ctx context.Context) error {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	s.shutDown = true
	if s.stopScheduler != nil {
		s.stopScheduler()
	}
	if s.httpServer == nil {
		return nil
	}
	if s.redirecter != nil {
		_ = s.redirecter.Shutdown(ctx)
	}
	return s.httpServer.Shutdown(ctx)
}
