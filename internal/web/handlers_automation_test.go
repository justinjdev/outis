// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/history"
)

func TestAutomationApprovalPageAndApprove(t *testing.T) {
	s := pipelineTestServer(t)
	preview := `{"profile_id":"default","profile_fields":{"email":"ada@example.com"},"tasks":[{"broker_name":"Acme","kind":"form","url":"https://acme.example/optout"}],"emails":[{"broker_id":"beta","to":"privacy@beta.example","from":"ada@example.com","subject":"Erasure request","body":"Please delete my data."}]}`
	if err := s.historyStore.CreateBatchApproval(history.BatchApproval{PlanID: "plan-1", ProfileID: "default", Digest: "d", Preview: preview, ExpiresAt: time.Now().Add(15 * time.Minute)}); err != nil {
		t.Fatal(err)
	}

	rec := do(t, s, http.MethodGet, "/automation", false)
	body := rec.Body.String()
	for _, want := range []string{"plan-1", "Acme", "privacy@beta.example", "Please delete my data."} {
		if rec.Code != 200 || !strings.Contains(body, want) {
			t.Fatalf("automation page missing %q (status %d)", want, rec.Code)
		}
	}

	form := url.Values{"plan_id": {"plan-1"}}.Encode()
	req := loopbackRequest(http.MethodPost, "/automation/approve", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec = httptest.NewRecorder()
	s.setupRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("approve: status %d body %s", rec.Code, rec.Body.String())
	}
	if err := s.historyStore.ConsumeBatchApproval("default", "plan-1", "d"); err != nil {
		t.Fatalf("approval not recorded: %v", err)
	}

	req = loopbackRequest(http.MethodPost, "/automation/approve", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec = httptest.NewRecorder()
	s.setupRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second approve: status %d, want 409", rec.Code)
	}
}

func TestAutomationApproveRequiresSameOriginBrowserRequest(t *testing.T) {
	s := pipelineTestServer(t)
	if err := s.historyStore.CreateBatchApproval(history.BatchApproval{PlanID: "p", ProfileID: "default", Digest: "d", Preview: "{}", ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"plan_id": {"p"}}.Encode()
	for name, header := range map[string]string{"curl": "", "cross-site": "cross-site"} {
		req := loopbackRequest(http.MethodPost, "/automation/approve", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if header != "" {
			req.Header.Set("Sec-Fetch-Site", header)
		}
		rec := httptest.NewRecorder()
		s.setupRouter().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, rec.Code)
		}
	}
	if err := s.historyStore.ConsumeBatchApproval("default", "p", "d"); err == nil {
		t.Fatal("a blocked request approved the batch")
	}
}

func postDecision(t *testing.T, s *Server, planID, decision, site string) int {
	t.Helper()
	req := loopbackRequest(http.MethodPost, "/automation/approve", strings.NewReader(url.Values{"plan_id": {planID}, "decision": {decision}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if site != "" {
		req.Header.Set("Sec-Fetch-Site", site)
	}
	rec := httptest.NewRecorder()
	s.setupRouter().ServeHTTP(rec, req)
	return rec.Code
}

func addApproval(t *testing.T, s *Server, planID, preview string) {
	t.Helper()
	if err := s.historyStore.CreateBatchApproval(history.BatchApproval{PlanID: planID, ProfileID: "default", Digest: "d-" + planID, Preview: preview, ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
}

const approveButton = `value="approve"`

func TestAutomationPageShowsEveryKindInFull(t *testing.T) {
	raw, err := os.ReadFile("../mcpserver/testdata/approval_previews.json")
	if err != nil {
		t.Fatal(err)
	}
	var previews map[string]json.RawMessage
	if err := json.Unmarshal(raw, &previews); err != nil {
		t.Fatal(err)
	}
	if len(previews) != len(history.AskKinds) {
		t.Errorf("%d kinds can be asked, the page knows %d", len(previews), len(history.AskKinds))
	}
	for kind, preview := range previews {
		s := pipelineTestServer(t)
		addApproval(t, s, "p", string(preview))
		body := html.UnescapeString(do(t, s, http.MethodGet, "/automation", false).Body.String())
		last := 0
		for _, want := range []string{"Title-" + kind, "to@one.example", "from@example.com", "note-one", "1 hidden characters", "detail-phone", "42",
			"Company-A", "Company-B", "<pre>Line-one\nLine-two</pre>", "change-name", "<pre>before-value</pre>", "<pre>after-value</pre>", approveButton, ">" + history.AskKinds[kind].Yes + "<", ">" + history.AskKinds[kind].No + "<"} {
			at := strings.Index(body[last:], want)
			if at < 0 {
				t.Errorf("%s: no %q after the facts before it", kind, want)
				continue
			}
			last += at
		}
	}
}

func TestAutomationPageWontApproveWhatItCantExplain(t *testing.T) {
	for name, preview := range map[string]string{
		"broken":             `{"ask":`,
		"empty":              `{}`,
		"fields only":        `{"profile_fields":{"email":"a@example.com"}}`,
		"unknown kind":       `{"ask":{"kind":"wire","title":"Pay?","text":"x"}}`,
		"unknown field":      `{"ask":{"kind":"reply","title":"Send?","to":"a@b.example","from":"c@d.example","text":"x","attachment":"id.pdf"}}`,
		"wrong type":         `{"ask":{"kind":"reply","title":"Send?","text":7}}`,
		"no title":           `{"ask":{"kind":"reply","text":"x"}}`,
		"says nothing":       `{"ask":{"kind":"reply","title":"Send?"}}`,
		"hidden tag in text": `{"ask":{"kind":"reply","title":"Send?","to":"a@b.example","from":"c@d.example","text":"x\udb40\udc41"}}`,
		"zero-width in text": `{"ask":{"kind":"reply","title":"Send?","to":"a@b.example","from":"c@d.example","text":"x\u200b"}}`,
		"no facts":           `{"ask":{"kind":"reply","title":"Send?","text":"x"}}`,
		"unknown key":        `{"ask":{"kind":"reply","title":"Send?","to":"a@b.example","from":"c@d.example","text":"x"},"letters":["a"]}`,
		"unknown task key":   `{"note":"n","tasks":[{"broker_name":"A","kind":"form","url":"https://a.example","extra":"x"}]}`,
		"unknown email key":  `{"emails":[{"broker_id":"a","to":"a@b.example","from":"c@d.example","subject":"s","body":"b","cc":"x@y.example"}]}`,
		"trailing data":      `{"note":"n"}{"note":"m"}`,
		"hidden in a letter": `{"emails":[{"broker_id":"a","to":"a@b.example","from":"c@d.example","subject":"s","body":"b\u200b"}]}`,
		"bidi in a change":   `{"ask":{"kind":"settings","title":"Save?","changes":[{"name":"n","before":"a","after":"b\u202e"}]}}`,
	} {
		s := pipelineTestServer(t)
		addApproval(t, s, "p", preview)
		body := do(t, s, http.MethodGet, "/automation", false).Body.String()
		if strings.Contains(body, approveButton) || !strings.Contains(body, `value="decline"`) || !strings.Contains(body, "can't be approved here") {
			t.Errorf("%s: wrong buttons", name)
		}
		if code := postDecision(t, s, "p", "approve", "same-origin"); code != http.StatusConflict {
			t.Errorf("%s: approve = %d, want 409", name, code)
		}
		if _, err := s.historyStore.ApprovedFor("default", "d-p"); err == nil {
			t.Errorf("%s: approved", name)
		}
	}
}

func TestAutomationDecline(t *testing.T) {
	s := pipelineTestServer(t)
	addApproval(t, s, "p", `{"note":"Let the agent retry"}`)
	for _, site := range []string{"", "cross-site"} {
		if code := postDecision(t, s, "p", "decline", site); code != http.StatusForbidden {
			t.Errorf("decline from %q = %d, want 403", site, code)
		}
	}
	if code := postDecision(t, s, "p", "perhaps", "same-origin"); code != http.StatusBadRequest {
		t.Errorf("unknown answer = %d, want 400", code)
	}
	if got, _ := s.historyStore.PendingBatchApprovals(); len(got) != 1 {
		t.Fatal("a refused answer ended the request")
	}
	if code := postDecision(t, s, "p", "decline", "same-origin"); code != http.StatusSeeOther {
		t.Errorf("decline = %d", code)
	}
	if code := postDecision(t, s, "p", "approve", "same-origin"); code != http.StatusConflict {
		t.Errorf("approve after decline = %d, want 409", code)
	}
	if code := postDecision(t, s, "p", "decline", "same-origin"); code != http.StatusConflict {
		t.Errorf("second decline = %d, want 409", code)
	}
}
