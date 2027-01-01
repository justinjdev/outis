// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/justinjdev/outis/internal/smtptest"
)

// formsServer is lettersServer where Spokeo and Acme only take a form.
func formsServer(t *testing.T) *Server {
	t.Helper()
	s := lettersServer(t, smtptest.Start(t))
	s.configPath = filepath.Join(t.TempDir(), "config.yaml")
	setOptions(s, func(c *config.Config) {
		c.Profiles[0].FirstName, c.Profiles[0].LastName, c.Profiles[0].City = "Jane", "Sample", "Sampleville"
		c.Profiles[0].AdditionalEmails = []string{"old@example.com"}
	})
	list := s.brokers().Brokers
	list[0].Email, list[0].OptOutURL = "", "https://www.spokeo.com/optout"
	s.brokers().Brokers = append(list,
		broker.Broker{ID: "acme", Name: "Acme Ads", OptOutURL: "https://acme.example/form", Region: "us", Category: "marketing"},
		broker.Broker{ID: "twin", Name: "Twin Site", Website: "https://www." + broker.OperatorIDs[0] + "-two.example", OptOutURL: "https://twin.example/form", Region: "us", Category: "people-search"},
		broker.Broker{ID: "mailed", Name: "Takes Email", Email: "p@mailed.example", OptOutURL: "https://mailed.example/form", Region: "us", Category: "marketing"},
		broker.Broker{ID: "nothing", Name: "Has Nothing", Region: "us", Category: "marketing"},
		broker.Broker{ID: "odd", Name: "Odd Link", OptOutURL: "javascript:alert(1)", Region: "us", Category: "marketing"},
		broker.Broker{ID: "europe", Name: "Europe Only", OptOutURL: "https://europe.example/form", Region: "eu", Category: "marketing"},
		broker.Broker{ID: "device", Name: "Device Co", OptOutURL: "https://device.example/form", Region: "us", Category: broker.DeviceIDCategory},
	)
	return s
}

func page(t *testing.T, s *Server, path string) string {
	t.Helper()
	rec := do(t, s, http.MethodGet, path, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func formAction(t *testing.T, s *Server, id, action string) {
	t.Helper()
	if rec := do(t, s, http.MethodPost, "/forms/"+id+"/"+action, false); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/forms") {
		t.Fatalf("%s %s: %d %q", action, id, rec.Code, rec.Header().Get("Location"))
	}
}

func sectionOf(page, id string) string {
	_, s, _ := strings.Cut(page, `id="`+id+`"`)
	s, _, _ = strings.Cut(s, "</section>")
	return s
}

func TestFormsListsWhoTakesNoEmail(t *testing.T) {
	s := formsServer(t)
	p := page(t, s, "/forms")
	if first := sectionOf(p, "first"); !strings.Contains(first, "Spokeo") || strings.Contains(first, "Acme Ads") {
		t.Errorf("the ones to start with: %s", first)
	}
	if rest := sectionOf(p, "rest"); !strings.Contains(rest, "Acme Ads") || !strings.Contains(rest, "Twin Site") || strings.Contains(rest, "Spokeo") {
		t.Errorf("the rest: %s", rest)
	}
	for _, name := range []string{"Takes Email", "Has Nothing", "Odd Link", "Europe Only", "Device Co"} {
		if strings.Contains(p, name) {
			t.Errorf("lists %s", name)
		}
	}
	if !strings.Contains(p, broker.OperatorIDs[0]+" Inc") {
		t.Error("does not say that a letter already names Twin Site")
	}
}

func TestFormSheetHasTheLinkAndTheDetails(t *testing.T) {
	s := formsServer(t)
	p := page(t, s, "/forms/spokeo")
	for _, want := range []string{`href="https://www.spokeo.com/optout"`, `data-value="Jane Sample"`, `data-value="Sampleville"`, `data-value="old@example.com"`, "link to your listing"} {
		if !strings.Contains(p, want) {
			t.Errorf("lacks %q", want)
		}
	}
	for _, id := range []string{"mailed", "odd", "missing"} {
		if rec := do(t, s, http.MethodGet, "/forms/"+id, false); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", id, rec.Code)
		}
		if rec := do(t, s, http.MethodPost, "/forms/"+id+"/sent", false); rec.Code != http.StatusNotFound {
			t.Errorf("sent %s: %d", id, rec.Code)
		}
	}
}

// Sending a form is asking, not an answer: Home must not call it done.
func TestSentFormIsRecordedAndWaits(t *testing.T) {
	s := formsServer(t)
	if strings.Contains(sectionOf(page(t, s, "/"), "waiting"), "Spokeo") {
		t.Error("Home waits for a company nobody asked")
	}
	formAction(t, s, "spokeo", "sent")
	formAction(t, s, "spokeo", "sent") // a second click
	recs, err := s.historyStore.GetAllRequests("default")
	if err != nil || len(recs) != 1 {
		t.Fatalf("%d records, %v", len(recs), err)
	}
	if r := recs[0]; r.SentMethod != history.MethodForm || r.Template != history.MethodForm || r.Status != history.StatusSent || r.PipelineStatus != history.PipelineFormFilled {
		t.Errorf("record = %+v", r)
	}
	p := page(t, s, "/forms")
	if !strings.Contains(sectionOf(p, "sent"), "Spokeo") || strings.Contains(sectionOf(p, "first"), "Spokeo") {
		t.Error("Spokeo did not move to the sent ones")
	}
	home := page(t, s, "/")
	if w := sectionOf(home, "waiting"); !strings.Contains(w, "Spokeo") || !strings.Contains(w, "You sent its form") {
		t.Errorf("Home, waiting: %s", w)
	}
	if strings.Contains(sectionOf(home, "gone"), "Spokeo") {
		t.Error("Home says Spokeo confirmed")
	}
}

func TestSkippedFormCanComeBack(t *testing.T) {
	s := formsServer(t)
	formAction(t, s, "acme", "leave")
	if !slices.Contains(s.getConfig().Options.ExcludedBrokers, "acme") {
		t.Fatal("not saved")
	}
	p := page(t, s, "/forms")
	if strings.Contains(sectionOf(p, "rest"), "Acme Ads") || !strings.Contains(sectionOf(p, "left"), "Acme Ads") {
		t.Error("Acme was not moved to the skipped ones")
	}
	formAction(t, s, "acme", "return")
	if p = page(t, s, "/forms"); !strings.Contains(sectionOf(p, "rest"), "Acme Ads") {
		t.Error("Acme did not come back")
	}
}

func TestLettersAndHomeLinkToForms(t *testing.T) {
	s := formsServer(t)
	for _, path := range []string{"/", "/letters"} {
		if !strings.Contains(page(t, s, path), `href="/forms"`) {
			t.Errorf("%s has no link to the forms", path)
		}
	}
}

// The short list names real entries that still take no email.
func TestFirstFormsAreInTheBrokerList(t *testing.T) {
	db, err := broker.BuiltIn()
	if err != nil {
		t.Fatal(err)
	}
	if len(firstForms) != 20 {
		t.Errorf("%d companies to start with", len(firstForms))
	}
	for _, f := range firstForms {
		b := db.FindByID(f.ID)
		if b == nil || !actions.TakesForm(b.For("US"), true) {
			t.Errorf("%s: %+v", f.ID, b)
		}
		if f.Why == "" || f.Expect == "" {
			t.Errorf("%s lacks its text", f.ID)
		}
	}
}

// A letter that went out while the company still took email is not its form.
func TestEarlierLetterIsNotASentForm(t *testing.T) {
	s := formsServer(t)
	if err := s.historyStore.Add(&history.Record{ProfileID: "default", BrokerID: "spokeo", BrokerName: "Spokeo", Email: "e", Template: "tdpsa", Status: history.StatusSent, SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if p := page(t, s, "/forms"); strings.Contains(sectionOf(p, "sent"), "Spokeo") || !strings.Contains(sectionOf(p, "first"), "Spokeo") {
		t.Error("the letter counts as the form")
	}
	formAction(t, s, "spokeo", "sent")
	if p := page(t, s, "/forms"); !strings.Contains(sectionOf(p, "sent"), "Spokeo") {
		t.Error("the form was not recorded")
	}
}
