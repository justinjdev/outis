// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/release"
)

// releaseServer is a smoke server at version running, with GitHub played by a
// local server that says tag is the newest. The count is how often it was asked.
func releaseServer(t *testing.T, running, tag string) (*Server, *int) {
	t.Helper()
	old := Version
	Version = running
	t.Cleanup(func() { Version = old })
	asked := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `"}`))
	}))
	t.Cleanup(gh.Close)
	s := smokeServer(t)
	s.dataDir, s.releaseURL = t.TempDir(), gh.URL
	return s, &asked
}

const bannerTitle = ">Outis 0.5.0 is out<"

func TestUpdateBanner(t *testing.T) {
	s, _ := releaseServer(t, "0.4.0", "outis-v0.5.0")
	if strings.Contains(get(t, s, "/").Body.String(), bannerTitle) {
		t.Fatal("banner before any check")
	}
	s.checkForUpdate(context.Background(), time.Now())
	for _, page := range []string{"/", "/settings", "/letters"} {
		body := get(t, s, page).Body.String()
		if !strings.Contains(body, bannerTitle) || !strings.Contains(body, release.Page("0.5.0")) || !strings.Contains(body, "You have 0.4.0.") {
			t.Errorf("%s does not say that 0.5.0 is out", page)
		}
	}

	// Hidden for this version on every page; Settings still tells.
	if rec := post(t, s, "/api/notices/ack", url.Values{"id": {"release-0.5.0"}, "redirect": {"/letters"}}); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/letters" {
		t.Fatalf("hide: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if strings.Contains(get(t, s, "/").Body.String(), bannerTitle) {
		t.Error("banner after it was hidden")
	}
	if body := get(t, s, "/settings").Body.String(); strings.Contains(body, bannerTitle) || !strings.Contains(body, "Outis 0.5.0 is out. You have 0.4.0.") {
		t.Error("Settings must go on showing the new version, without the banner")
	}
	if err := release.Check(context.Background(), releaseAt(t, "outis-v0.6.0"), s.dataDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(get(t, s, "/").Body.String(), ">Outis 0.6.0 is out<") {
		t.Error("hiding one version hid the next")
	}
	for _, id := range []string{"release-", "release-dev", "release-0.5.0<b>"} {
		if rec := post(t, s, "/api/notices/ack", url.Values{"id": {id}}); rec.Code != http.StatusBadRequest {
			t.Errorf("%q accepted: %d", id, rec.Code)
		}
	}
}

// Only a server install gets the line to paste.
func TestUpdateBannerLine(t *testing.T) {
	s, _ := releaseServer(t, "0.4.0", "outis-v0.5.0")
	s.checkForUpdate(context.Background(), time.Now())
	for _, installed := range []bool{true, false} {
		s.claudeHost = func() claudeHost { return claudeHost{installed: installed} }
		if got := strings.Contains(get(t, s, "/").Body.String(), "download/proxmox.sh"); got != installed {
			t.Errorf("installed by install.sh: %v, line shown: %v", installed, got)
		}
	}
}

func releaseAt(t *testing.T, tag string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"tag_name":"` + tag + `"}`)) }))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestUpdateCheckSwitch(t *testing.T) {
	s, asked := releaseServer(t, "0.4.0", "outis-v0.5.0")
	now := time.Now()
	if rec := post(t, s, "/settings/updates", url.Values{}); rec.Code != http.StatusOK || !s.getConfig().Options.NoUpdateCheck {
		t.Fatalf("switch off: %d", rec.Code)
	}
	s.checkForUpdate(context.Background(), now)
	if *asked != 0 {
		t.Fatal("asked GitHub while switched off")
	}
	if post(t, s, "/settings/updates", url.Values{"update_check": {"1"}}); s.getConfig().Options.NoUpdateCheck {
		t.Fatal("switch on did not save")
	}
	for _, at := range []time.Time{now, now.Add(time.Hour), now.Add(23 * time.Hour), now.Add(25 * time.Hour)} {
		s.checkForUpdate(context.Background(), at)
	}
	if *asked != 2 {
		t.Errorf("asked %d times in 25 hours, want 2", *asked)
	}
	// What an earlier check found is not shown once it is off.
	post(t, s, "/settings/updates", url.Values{})
	if body := get(t, s, "/settings").Body.String(); strings.Contains(body, "0.5.0 is out") {
		t.Error("the new version shows while switched off")
	}
}

func TestUpdateCheckNeedsAReleaseAndASetup(t *testing.T) {
	s, asked := releaseServer(t, "dev", "outis-v0.5.0")
	s.checkForUpdate(context.Background(), time.Now())
	if !strings.Contains(get(t, s, "/settings").Body.String(), "This is a development build") {
		t.Error("Settings does not say why there is no check")
	}
	Version = "0.4.0"
	fresh := newTestServer(t, nil)
	fresh.releaseURL = s.releaseURL
	fresh.checkForUpdate(context.Background(), time.Now())
	if *asked != 0 {
		t.Errorf("asked %d times", *asked)
	}
	if fresh.updateFor(nil) != nil {
		t.Error("a notice before setup")
	}
}

func TestUpdateChecksRunUntilClosed(t *testing.T) {
	s, _ := releaseServer(t, "0.4.0", "outis-v0.5.0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.runUpdateChecks(ctx); close(done) }()
	for end := time.Now().Add(10 * time.Second); release.Load(s.dataDir).Version == "" && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still running after the server closed")
	}
	if v := release.Load(s.dataDir).Version; v != "0.5.0" {
		t.Errorf("found %q", v)
	}
}
