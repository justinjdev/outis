// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// other is a second address of the same site, for what leads elsewhere.
type demoState struct{ origin, other, configPath string }

// review is how the person gets to see the demo's pages.
func (d *demoState) review() string {
	return fmt.Sprintf("The user can open them with: outis --config %s serve --port 8081", d.configPath)
}

// NewDemo builds an isolated config and fake broker site. The loopback exception
// is tied to this listener, never a tool argument.
func NewDemo(headless bool, chromePath string) (*Service, func(), error) {
	dir, err := os.MkdirTemp("", "outis-mcp-demo-")
	if err != nil {
		return nil, nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = listener.Close()
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	origin, other := "http://"+listener.Addr().String(), "http://"+second.Addr().String()
	srv := &http.Server{Handler: demoHandler(other), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(listener) }()
	go func() { _ = srv.Serve(second) }()
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	bs := []broker.Broker{}
	for _, item := range []struct{ ID, Name, Path string }{
		{"demo-form", "Demo: simple form", "/form"},
		{"demo-steps", "Demo: multiple steps", "/steps"},
		{"demo-verification", "Demo: human handoff", "/verification"},
		{"demo-confirm", "Demo: confirmation link", "/confirm"},
		{"demo-error", "Demo: rejected submission", "/error-form"},
	} {
		bs = append(bs, broker.Broker{ID: item.ID, Name: item.Name, Website: origin, OptOutURL: origin + item.Path, Region: "eu"})
	}
	tasks := bs
	// For the American only, so the assistant's tasks stay the five above.
	for _, name := range demoFormNames() {
		bs = append(bs, broker.Broker{ID: "demo-" + name, Name: "Demo form: " + name, Website: origin, OptOutURL: origin + "/forms/" + name, Region: "global", Countries: []string{"US"}})
	}
	db := &broker.BrokerDatabase{Brokers: bs}
	brokerPath := filepath.Join(dir, "brokers.yaml")
	if err := db.Save(brokerPath); err != nil {
		cleanup()
		return nil, nil, err
	}
	cfg := &config.Config{Profiles: []config.NamedProfile{{ID: "default", Profile: config.Profile{FirstName: "Demo", LastName: "Person", Email: "demo@example.invalid", Country: "NO", City: "Oslo"}}, {ID: "us", Profile: demoAmerican}}, Options: config.Options{SendMode: "manual", Template: "gdpr", BrokerFile: brokerPath, Regions: []string{"eu"}, DailySendLimit: 10}}
	configPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(configPath, cfg); err != nil {
		cleanup()
		return nil, nil, err
	}
	s, err := New(Options{ConfigPath: configPath, BrokerPath: brokerPath, ProfileID: "default", Headless: headless, ChromePath: chromePath})
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	s.demo = &demoState{origin: origin, other: other, configPath: configPath}
	for _, b := range tasks {
		kind := history.TaskManualForm
		if b.ID == "demo-confirm" {
			kind = history.TaskConfirm
		}
		if _, err := s.store.EnsureAutomationTask("default", b.ID, b.Name, kind, b.OptOutURL, "human"); err != nil {
			_ = s.Close()
			cleanup()
			return nil, nil, err
		}
	}
	fmt.Fprintf(os.Stderr, "Isolated demo data: %s\n%s\n", dir, s.demo.review())
	return s, cleanup, nil
}

// demoAmerican is made up. Their details fit the forms in demoforms.
var demoAmerican = config.Profile{
	FirstName: "Sample", LastName: "American", Email: "sample@example.invalid", Phone: "+1 512 555 0100",
	Address: "1 Sample Street", City: "Austin", State: "Texas", ZipCode: "78701", Country: "US", DateOfBirth: "1990-04-05",
	AdvertisingIDs: []config.AdvertisingID{{Label: "Phone", ID: "11111111-2222-4333-8444-555555555555"}},
}

func demoHandler(other string) http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Outis local demo</title></head><body><h1>Fictional data broker</h1><p>This is a local test. No request reaches a real broker.</p>`+body+`</body></html>`) //nolint:gosec // body is a page built in here, never text from the request
	}
	mux.HandleFunc("/forms/{name}", handleDemoForm(write, other))
	mux.HandleFunc("/form", func(w http.ResponseWriter, r *http.Request) {
		write(w, `<h2>Remove my information</h2><form method="post" action="/received"><label>First name <input name="first_name" required></label><label>Email <input type="email" name="email" required></label><label>Country <select name="country"><option>Norway</option><option>Sweden</option></select></label><label><input type="checkbox" name="consent" required>I request deletion of my personal data</label><button type="submit">Submit request</button></form>`)
	})
	mux.HandleFunc("/steps", func(w http.ResponseWriter, r *http.Request) {
		write(w, `<h2>Step one</h2><form onsubmit="event.preventDefault();document.querySelector('h2').textContent='Step two';this.onsubmit=null;this.method='post';this.action='/received';this.innerHTML='<label>City <input name=city required></label><button type=submit>Submit request</button>'"><label>Email <input type="email" required></label><button type="submit">Next step</button></form>`)
	})
	mux.HandleFunc("/verification", func(w http.ResponseWriter, r *http.Request) {
		write(w, `<section id="challenge"><h2>Simulated human verification</h2><p>For this demo, click the button to complete the simulated challenge.</p><input name="captcha" placeholder="Security code" readonly><button onclick="document.getElementById('challenge').remove();document.getElementById('request').hidden=false">Complete demo verification</button></section><form id="request" hidden method="post" action="/received"><label>Email <input type="email" required></label><button type="submit">Submit request</button></form>`)
	})
	mux.HandleFunc("/confirm", func(w http.ResponseWriter, r *http.Request) {
		write(w, `<h2>Your request has been confirmed.</h2><p>We will process your removal request.</p>`)
	})
	mux.HandleFunc("/received", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		write(w, `<h2>Your request has been received.</h2><p>Reference: DEMO-123. We will process your request.</p>`)
	})
	mux.HandleFunc("/error-form", func(w http.ResponseWriter, r *http.Request) {
		write(w, `<form method="post" action="/rejected"><label>Email <input name="email" type="email" required></label><button>Submit request</button></form>`)
	})
	mux.HandleFunc("/rejected", func(w http.ResponseWriter, r *http.Request) {
		write(w, `<h2>Your request was not submitted.</h2><p>Please contact support. This demonstrates an uncertain/failed result.</p>`)
	})
	return mux
}
