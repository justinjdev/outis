// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package inbox

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// testdata/broker_replies.json: wording lifted from real broker replies, with
// the verdict each one has to get.
func TestBrokerReplies(t *testing.T) {
	raw, err := os.ReadFile("testdata/broker_replies.json")
	if err != nil {
		t.Fatal(err)
	}
	var replies []struct {
		Name, Subject, Body string
		Want                ResponseType
	}
	if err := json.Unmarshal(raw, &replies); err != nil {
		t.Fatal(err)
	}
	for _, r := range replies {
		t.Run(r.Name, func(t *testing.T) {
			got := ClassifyResponse(&Email{Subject: r.Subject, Body: r.Body})
			if got.Type != r.Want {
				t.Errorf("got %s (confidence %.2f), want %s", got.Type, got.Confidence, r.Want)
			}
			if got.Confidence == 1 && got.NeedsReview {
				t.Error("a test email should not need review")
			}
		})
	}
}

// Negated or future wording must not close a request as removed.
func TestNegatedSuccessIsNotSuccess(t *testing.T) {
	for _, e := range []Email{
		{Subject: "Re: your request", Body: "We are unable to confirm that your data has been deleted at this time."},
		{Subject: "Your data was not deleted"},
		{Subject: "Account could not be deleted"},
		{Subject: "Re: your request", Body: "Your data will be deleted once you verify your identity. Your request has been processed pending verification."},
	} {
		got := ClassifyResponse(&e)
		if got.Type == ResponseSuccess && !got.NeedsReview {
			t.Errorf("%q / %q: success at %.2f without review", e.Subject, e.Body, got.Confidence)
		}
	}
	// done-tense wording is still a success
	if got := ClassifyResponse(&Email{Subject: "Your data has been deleted"}); got.Type != ResponseSuccess {
		t.Errorf("done-tense subject: got %s", got.Type)
	}
	// a success that also asks for a form goes to review
	if got := ClassifyResponse(&Email{Body: "We have removed your profile. Please complete the form to finish."}); got.Type == ResponseSuccess && !got.NeedsReview {
		t.Error("success with a form request not sent to review")
	}
}

// An acknowledgment that quotes our own letter ("Confirm the deletion to me in
// writing", "tell the recipients to do the same") must stay pending: the
// quoted request is not the broker's answer.
func TestAcknowledgmentQuotingOurLetterStaysPending(t *testing.T) {
	letter := "Under Article 17 of the GDPR I ask you to delete all personal data you hold about me.\n" +
		"1. Delete all personal data about me from your databases.\n" +
		"2. Remove it from any data broker networks and partner sharing arrangements, and tell the recipients to do the same.\n" +
		"3. Confirm the deletion to me in writing.\n" +
		"If you need anything more to verify my identity or find my records, reply to m@x.com."
	quoted := "> " + strings.ReplaceAll(letter, "\n", "\n> ")
	for name, body := range map[string]string{
		"on-wrote":  "We received your request and will respond within 30 days.\n\nOn Mon, 7 Dec 2026, M <m@x.com> wrote:\n" + quoted,
		"original":  "We received your request.\n\n-----Original Message-----\nFrom: m@x.com\n" + letter,
		"no-header": "We received your request and will respond within 30 days.\n\n" + quoted,
	} {
		got := ClassifyResponse(&Email{Subject: "Re: Erasure request", Body: body})
		if got.Type != ResponsePending {
			t.Errorf("%s: got %s (review=%v), want pending", name, got.Type, got.NeedsReview)
		}
	}
}

func TestLongEmails(t *testing.T) {
	filler := strings.Repeat("Our offices are open on weekdays from nine to five.\n", 20000) // 1 MB
	const done, working = "We have deleted your personal data from our systems.\n", "We have received your request and are processing it.\n"
	for name, c := range map[string]struct {
		e      Email
		want   ResponseType
		review bool
	}{
		"final answer first":    {Email{Body: done + filler}, ResponseSuccess, true},
		"no data first":         {Email{Body: "We do not hold any personal data about you.\n" + filler}, ResponseNoData, true},
		"refusal first":         {Email{Body: "We cannot process your request and have to deny it.\n" + filler}, ResponseRejected, true},
		"working first":         {Email{Body: working + filler}, ResponsePending, false},
		"nothing said":          {Email{Body: filler}, ResponseUnknown, true},
		"web page, long styles": {Email{HTMLBody: "<html><style>" + filler + "</style><p>" + working + "</p></html>"}, ResponsePending, false},
		"the same as its text":  {Email{Body: "<html><style>" + filler + "</style><p>" + working + "</p></html>"}, ResponsePending, false},
		"short":                 {Email{Body: done}, ResponseSuccess, false},
		"long subject":          {Email{Subject: strings.Repeat("a ", 30000), Body: done}, ResponseSuccess, true},
		"link at the end":       {Email{Body: filler + "https://acme.example/opt-out"}, ResponseFormRequired, false},
	} {
		got := ClassifyResponse(&c.e)
		if got.Type != c.want || got.NeedsReview != c.review || c.review && got.Confidence > 0.5 {
			t.Errorf("%s: %s, review %v, confidence %v", name, got.Type, got.NeedsReview, got.Confidence)
		}
		if text := textOf(&c.e); len(text.content) > maxReadText || len(text.own) > maxReadText || len(text.subject) > maxReadSubject {
			t.Errorf("%s: reads %d, %d and %d bytes", name, len(text.subject), len(text.content), len(text.own))
		}
	}
	// wherever the cut falls, characters stay whole
	for i := range 4 {
		if text := textOf(&Email{Body: strings.Repeat("a", i) + strings.Repeat("\U0001F600", maxReadText)}); !utf8.ValidString(text.content) || !text.cut {
			t.Errorf("cut inside a character after %d", i)
		}
	}
}

func TestNegationFarIntoTheText(t *testing.T) {
	for negation, want := range map[string]int{"not ": 0, "never, as " + strings.Repeat("ü", 30) + " ": 0, "not. ": 1, "not " + strings.Repeat("ü", 41) + " ": 1} {
		for _, before := range []string{"", strings.Repeat("ü ", 2000)} {
			if n := min(countSuccess(successPatterns, before+negation+"successfully deleted"), 1); n != want {
				t.Errorf("%q after %d bytes: %d", negation, len(before), n)
			}
		}
	}
}
