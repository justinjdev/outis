// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// allBrokersServer is lettersServer with more of the broker list: two that can
// be written to besides Spokeo, one without an address.
func allBrokersServer(t *testing.T) *Server {
	t.Helper()
	s := lettersServer(t, smtptest.Start(t))
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	s.brokers().Brokers = append(s.brokers().Brokers,
		broker.Broker{ID: "acme", Name: "Acme Ads", Email: "privacy@acme.example", Region: "us", Category: "marketing"},
		broker.Broker{ID: "globex", Name: "Globex", Email: "dpo@globex.example", Region: "us", Category: "marketing"},
		broker.Broker{ID: "silent", Name: "Silent Co", Region: "us", Category: "marketing"},
	)
	return s
}

var everyoneValue = regexp.MustCompile(`name="everyone" value="([0-9a-f]+)"`)

func everyone(t *testing.T, page string) string {
	t.Helper()
	m := everyoneValue.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the page does not offer to write to the other brokers")
	}
	return m[1]
}

func TestLettersOfferEveryOtherBroker(t *testing.T) {
	s := allBrokersServer(t)
	page := getLetters(t, s)
	_, section, _ := strings.Cut(page, `id="everyone"`)
	section, _, _ = strings.Cut(section, "</section>")
	for _, want := range []string{"3 other data brokers", "Acme Ads", "privacy@acme.example", "Globex", "Spokeo", "Dear Spokeo privacy team,", "50 a day"} {
		if !strings.Contains(section, want) {
			t.Errorf("section lacks %q", want)
		}
	}
	for _, id := range append([]string{"Silent Co"}, broker.OperatorIDs...) {
		if strings.Contains(section, id) {
			t.Errorf("%s is in the section", id)
		}
	}
}

func TestLettersApproveEveryOtherBroker(t *testing.T) {
	s := allBrokersServer(t)
	token := everyone(t, getLetters(t, s))

	if rec := post(t, s, "/letters/everyone", url.Values{"action": {"start"}, "everyone": {"0123"}}); rec.Code != http.StatusConflict || s.getConfig().Schedule.Sends() {
		t.Errorf("an approval of another list: %d", rec.Code)
	}
	if rec := post(t, s, "/letters/everyone", url.Values{"action": {"start"}, "everyone": {token}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	saved, err := config.Load(s.configPath)
	if err != nil || !saved.Schedule.Enabled || !slices.Equal(saved.Schedule.AllBrokers, []string{"default"}) {
		t.Fatalf("saved %+v, %v", saved.Schedule, err)
	}
	if gated, err := s.act().CycleGated(); gated || err != nil {
		t.Error("the first-send card still blocks automation for the person who approved")
	}

	asked(t, s, "acme", time.Now(), "")
	page := getLetters(t, s)
	if !strings.Contains(page, "1 of 3") || everyoneValue.MatchString(page) {
		t.Error("the page does not show how far it is")
	}

	if rec := post(t, s, "/letters/everyone", url.Values{"action": {"stop"}}); rec.Code != http.StatusSeeOther || s.getConfig().Schedule.Sends() {
		t.Error("it did not stop")
	}
	if !s.getConfig().Schedule.Enabled {
		t.Error("stopping the letters also stopped the mailbox checks")
	}
}

func TestLettersToEveryoneNeedAWorkingAccount(t *testing.T) {
	s := allBrokersServer(t)
	token := everyone(t, getLetters(t, s))
	setOptions(s, func(c *config.Config) { c.Options.DryRun = true })
	if everyoneValue.MatchString(getLetters(t, s)) {
		t.Error("offered while sending is off")
	}
	if rec := post(t, s, "/letters/everyone", url.Values{"action": {"start"}, "everyone": {token}}); rec.Code != http.StatusBadRequest || s.getConfig().Schedule.Sends() {
		t.Errorf("started while sending is off: %d", rec.Code)
	}
}

// Hundreds of companies: all of them count, none of the lists runs on forever.
func TestHomeCountsEveryBroker(t *testing.T) {
	s := lettersServer(t, smtptest.Start(t))
	for i := range 500 {
		s.brokers().Brokers = append(s.brokers().Brokers, broker.Broker{ID: fmt.Sprintf("b%03d", i), Name: fmt.Sprintf("Broker %03d", i), Email: "p@b.example", Region: "us", Category: "marketing"})
	}
	asked(t, s, "b001", time.Now(), history.PipelineConfirmed)
	page := homePage(t, s)
	if !strings.Contains(page, "511 companies may still see you") { // 11 operators, Spokeo and 500, less one
		t.Errorf("headline: %s", regexp.MustCompile(`(?s)<h1>.*?</h1>`).FindString(page))
	}
	if n := strings.Count(page, `class="eye-seg`); n != eyeMax {
		t.Errorf("%d segments, want %d", n, eyeMax)
	}
	if n := strings.Count(page, `class="eye-seg eye-gone"`); n != 1 {
		t.Errorf("%d segments are dark, want 1 for the one company that let go", n)
	}
	list := inGroup(t, page, "new")
	if n := strings.Count(list, "<li>"); n > homeRows+1 {
		t.Errorf("%d rows", n)
	}
	if !strings.Contains(list, fmt.Sprintf("%d more", 511-homeRows)) {
		t.Errorf("the rest is not counted: %.600s", list)
	}
}
