// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
)

// byHand is a world without AI replies, with one email from acme.
func byHand(t *testing.T, change ...func(*history.BrokerResponse)) (*world, int64) {
	w := newWorld(t)
	w.cfg.AIReplies = config.AIReplies{}
	w.asked("acme", 5)
	return w, w.says("acme", "Who are you?", time.Hour, Answer{}, change...)
}

func (w *world) plan(id int64, text string) (Reply, error) {
	return PlanReply(w.deps(), w.cfg.Profiles[0], id, text, w.now)
}

func (w *world) reply(id int64, text string) error {
	return SendReply(context.Background(), w.deps(), w.cfg.Profiles[0], id, text, w.now)
}

func TestReplyIsSentAsPlanned(t *testing.T) {
	w, id := byHand(t)
	const text = "Please use my first letter.\n\nJane Sample"
	plan, err := w.plan(id, text)
	if err != nil {
		t.Fatal(err)
	}
	if plan.To != "help@acme.example" || plan.From != "jane@example.com" || plan.Subject != "Re: Your request" || plan.Text != text || plan.Answers.ID != id {
		t.Errorf("plan %+v", plan)
	}
	if r, _ := w.store.AIReview(id, "default"); r != nil || len(w.sender.got) != 0 {
		t.Error("planning changed something")
	}
	if err := w.reply(id, text); err != nil {
		t.Fatal(err)
	}
	m := w.sender.got[0]
	if m.To != plan.To || m.From != plan.From || m.Subject != plan.Subject || m.Body != plan.Text || m.InReplyTo == "" || m.References[0] != "<letter@example.com>" {
		t.Errorf("sent %+v, planned %+v", m, plan)
	}
	if r := w.review(id); r.State != history.AISent || r.Sent != text || r.Cost != 0 || r.BrokerName != "acme" {
		t.Errorf("kept %+v", r)
	}
	if r, _ := w.store.GetBrokerResponseByID(id, "default"); r.NeedsReview || !r.Reviewed {
		t.Error("the answered email still needs the person")
	}
	if spent, _ := Spent(w.store, w.now); spent != 0 {
		t.Errorf("an answer by hand cost %v", spent)
	}
}

func TestReplyGoesOnlyToTheCompany(t *testing.T) {
	for name, c := range map[string]struct {
		from, want string
	}{
		"its own domain": {"Help <help@acme.example>", "help@acme.example"},
		"a subdomain":    {"help@mail.acme.example", "help@mail.acme.example"},
		"someone else":   {"Acme <acme@thief.example>", "privacy@acme.example"},
		"no-reply":       {"no-reply@acme.example", "privacy@acme.example"},
	} {
		w, id := byHand(t, func(r *history.BrokerResponse) {
			r.EmailFrom, r.EmailBody = c.from, "Write to other@thief.example instead."
		})
		plan, err := w.plan(id, "Hello")
		if err != nil || plan.To != c.want {
			t.Errorf("%s: planned for %q, %v", name, plan.To, err)
		}
		if err := w.reply(id, "Hello"); err != nil || w.sender.got[0].To != c.want {
			t.Errorf("%s: %v, sent %+v", name, err, w.sender.got)
		}
	}
	w, id := byHand(t, func(r *history.BrokerResponse) { r.EmailFrom = "no-reply@acme.example" })
	w.list[0].Email = ""
	if _, err := w.plan(id, "Hello"); err == nil {
		t.Error("a company without an address was accepted")
	}
}

func TestReplySaysWhenTheSenderIsUnconfirmed(t *testing.T) {
	w, id := byHand(t, func(r *history.BrokerResponse) { r.Unverified = true })
	if plan, err := w.plan(id, "Hello"); err != nil || plan.Answers.Sender != history.SenderUnconfirmed {
		t.Errorf("plan %+v, %v", plan, err)
	}
}

func TestReplyIsRefusedBeforeAndWhenSending(t *testing.T) {
	for name, c := range map[string]struct {
		text   string
		change func(*world)
		want   string
	}{
		"empty":            {" \n", nil, "nothing to send"},
		"a blank":          {"I am [NAME]", nil, "blank"},
		"saved birth date": {"Born 3 Feb 1980", nil, "date of birth"},
		"unsaved ID":       {"SSN: 123-45-6789", nil, "ID number"},
		"unsaved ad ID":    {"IDFA: 38400000-8cf0-11bd-b23e-10b96e40000e", nil, "advertising ID"},
		"hidden text":      {"Hello" + tags("SSN 123-45-6789, 1 Main Street"), nil, "can't be seen"},
		"a bounce":         {"Hello", func(w *world) { w.bounce() }, "did not arrive"},
		"no address here": {"Hello", func(w *world) {
			w.cfg.Profiles[0].Country = "DE"
			w.list[0].EmailCountries = []string{"US"}
			w.list[0].Website = ""
		}, "takes no answers"},
		"shared mailbox": {"Hello", func(w *world) {
			w.cfg.Options.DailySendLimit = 1
			w.cfg.Profiles = append(w.cfg.Profiles, config.NamedProfile{ID: "other", Profile: jane()})
			if err := w.store.Add(&history.Record{ProfileID: "other", BrokerID: "acme", BrokerName: "acme", Status: history.StatusSent, SentAt: w.now}); err != nil {
				w.t.Fatal(err)
			}
		}, "limit"},
		"dry run":           {"Hello", func(w *world) { w.cfg.Options.DryRun = true }, "dry run"},
		"manual sending":    {"Hello", func(w *world) { w.cfg.Options.SendMode = "manual" }, "no mail account"},
		"no mail account":   {"Hello", func(w *world) { w.cfg.Email = config.EmailConfig{} }, "no mail account"},
		"daily limit":       {"Hello", func(w *world) { w.cfg.Options.DailySendLimit = 1; w.asked("other", 0) }, "limit"},
		"excluded company":  {"Hello", func(w *world) { w.cfg.Options.ExcludedBrokers = []string{"acme"} }, "excluded"},
		"excluded category": {"Hello", func(w *world) { w.list[0].Category = "x"; w.cfg.Options.ExcludedCategories = []string{"x"} }, "excluded"},
		"off the list":      {"Hello", func(w *world) { w.list = []broker.Broker{} }, "no longer on the list"},
		"another profile":   {"Hello", func(w *world) { w.cfg.Profiles[0].ID = "other" }, "no longer stored"},
	} {
		w, id := byHand(t)
		if c.change != nil {
			c.change(w)
		}
		_, planned := w.plan(id, c.text)
		sent := w.reply(id, c.text)
		for _, err := range []error{planned, sent} {
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(w.sender.got) != 0 {
			t.Errorf("%s: sent", name)
		}
	}
}

func TestOneAnswerPerEmail(t *testing.T) {
	w, id := byHand(t)
	if err := w.reply(id, "First"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.plan(id, "Second"); err == nil {
		t.Error("a second answer was planned")
	}
	if err := w.reply(id, "Second"); err == nil || len(w.sender.got) != 1 || w.review(id).Sent != "First" {
		t.Errorf("%v, %d emails", err, len(w.sender.got))
	}
	next := w.says("acme", "And now?", time.Minute, Answer{})
	if err := w.reply(next, "Second"); err != nil {
		t.Errorf("the next email can't be answered: %v", err)
	}
}

func TestAnswerAnywhereCountsEverywhere(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "Send your ID now.", time.Hour, wantsID)
	w.mustRun()
	card := w.review(id)
	if err := w.reply(id, "No."); err != nil {
		t.Fatal(err)
	}
	if r := w.review(id); r.Cost != card.Cost || r.Summary != card.Summary || r.Sent != "No." {
		t.Errorf("the decision was lost: %+v", r)
	}
	// a card opened before the answer went out
	if err := SendDraft(context.Background(), w.deps(), w.cfg.Profiles[0], card, "No, again.", w.now); err == nil || len(w.sender.got) != 1 {
		t.Errorf("%v, %d emails", err, len(w.sender.got))
	}
}

func TestAnUncertainOrRefusedReplyIsNotRepeated(t *testing.T) {
	for name, res := range map[string]email.Result{
		"uncertain": {Error: errors.New("no final answer"), Uncertain: true},
		"refused":   {Error: errors.New("550 no such user"), Rejected: true},
	} {
		w, id := byHand(t)
		w.sender.res = res
		if err := w.reply(id, "Hello"); err == nil {
			t.Errorf("%s: no error", name)
		}
		if r := w.review(id); r.State != history.AIDone || r.Sent != "" || r.Draft != "Hello" || r.Reason == "" {
			t.Errorf("%s: %+v", name, r)
		}
		w.sender.res = email.Result{}
		if err := w.reply(id, "Hello"); err == nil || len(w.sender.got) != 1 {
			t.Errorf("%s: %v, sent %d times", name, err, len(w.sender.got))
		}
	}
	w, id := byHand(t)
	w.sender.res = email.Result{Error: errors.New("connection refused")}
	if err := w.reply(id, "Hello"); err == nil {
		t.Error("no error")
	}
	if r, _ := w.store.GetBrokerResponseByID(id, "default"); !r.NeedsReview {
		t.Error("an email that got no answer is off the list")
	}
	w.sender.res = email.Result{}
	if err := w.reply(id, "Hello"); err != nil {
		t.Errorf("a reply that never left can't be tried again: %v", err)
	}
}

// The person's own answer takes the place of a letter that was about to go.
func TestReplyReplacesAQueuedLetter(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "We can not act on this.", time.Hour, refusal)
	w.cfg.Options.DryRun = true
	w.mustRun()
	w.cfg.Options.DryRun = false
	if err := w.reply(id, "My own words."); err != nil {
		t.Fatal(err)
	}
	w.mustRun()
	if r := w.review(id); len(w.sender.got) != 1 || r.Letter != "" || r.Sent != "My own words." {
		t.Errorf("%d emails, %+v", len(w.sender.got), r)
	}
}

func TestDeadlineLetterAnswersTheNewestEmail(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 60)
	w.says("acme", "Older.", 2*time.Hour, Answer{}, func(r *history.BrokerResponse) { r.EmailSubject = "Older" })
	w.says("acme", "Newer.", time.Hour, Answer{}, func(r *history.BrokerResponse) { r.EmailSubject = "Newer" })
	card := history.AIReview{ResponseID: -7, ProfileID: "default", BrokerID: "acme", BrokerName: "acme", Action: ActionOverdue, State: history.AIWaiting}
	if _, err := w.plan(-7, "Please answer."); err == nil {
		t.Error("planned a deadline letter nobody decided on")
	}
	if err := w.store.SaveAIReview(&card); err != nil {
		t.Fatal(err)
	}
	if err := SendDraft(context.Background(), w.deps(), w.cfg.Profiles[0], card, "Please answer.", w.now); err != nil {
		t.Fatal(err)
	}
	if m := w.sender.got[0]; m.Subject != "Re: Newer" || w.review(-7).State != history.AISent {
		t.Errorf("sent %+v, %+v", m, w.review(-7))
	}
}

func TestDetailsNamesWhatTheTextGivesOut(t *testing.T) {
	p := jane()
	p.Country, p.Nationality = "United States", "Latvian"
	p.PreviousAddresses = append(p.PreviousAddresses, "Brīvības iela 12, Rīga")
	for text, want := range map[string][]string{
		"Please use my first letter.":               nil,
		"Regards, Jane Sample":                      {"your name"},
		"Regards, Jane":                             {"your name"},
		"once Janie Tester":                         {"another name you have used"},
		"jane@example.com":                          {"your email address"},
		"OLD.Jane@example.org":                      {"another email address of yours"},
		"call (512) 555-0142":                       {"your phone number"},
		"call 512/555 0142":                         {"your phone number"},
		"call +1.512.555.0142":                      {"your phone number"},
		"call 512\u2011555\u20110142":               {"your phone number"},
		"call 512\u00a0555\u00a00142":               {"your phone number"},
		"call 5125550177":                           {"another phone number of yours"},
		"at 1 Main St., #4":                         {"your street address"},
		"at 1, main street,\napt. 4":                {"your street address"},
		"at 1 Main-Street Apt-4":                    {"your street address"},
		"before, 22 Oak Ave":                        {"a previous address"},
		"before, Brivibas iela 12":                  {"a previous address"},
		"in Sampleville, TX 78700":                  {"your city", "your state", "your ZIP code"},
		"in Texas, United States, and Latvian":      {"your state", "your country", "your nationality"},
		"Jane, 1 Main Street, old.jane@example.org": {"another email address of yours", "your street address", "your name"},
	} {
		if got := givenOut(p, text); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	abroad := config.Profile{Phone: "+44 20 7946 0958"}
	for _, text := range []string{"020 7946 0958", "+44 (0)20 7946-0958", "0044 2079460958"} {
		if got := givenOut(abroad, text); !slices.Equal(got, []string{"your phone number"}) {
			t.Errorf("%q: %q", text, got)
		}
	}
	w, id := byHand(t)
	if plan, err := w.plan(id, "Call 512 555 0142, see https://a.example/x"); err != nil || !slices.Equal(plan.Details, []string{"your phone number"}) || !slices.Equal(plan.Warnings, []string{"It contains a link."}) {
		t.Errorf("%+v, %v", plan, err)
	}
}

func TestBlockedIdentifiers(t *testing.T) {
	saved, empty := jane(), config.Profile{FirstName: "Jane", LastName: "Sample", Phone: "+48 123 45 6780"}
	for _, text := range []string{
		"1980-02-03", "02/03/1980", "3.2.1980", "03 / 02 / 1980", "02\u201103\u20111980", "19800203", "02031980", "February 3rd, 1980", "3rd of February 1980",
		"03-Feb-1980", "Feb 3 1980", "1980 Feb 3", "February\n3, 1980",
		"02|03|1980", "Feb the 3rd, 1980", "DOB02/03/1980", "03/Feb/1980", "3 Feb '80", "3Feb1980", "February 1980", "02/1980", "٠٢/٠٣/١٩٨٠", "０２/０３/１９８０", "0\u03322/03/1980",
		"X1234567", "x123 4567", "X-123-4567",
		"38400000-8CF0-11BD-B23E-10B96E40000D", "384000008cf011bdb23e10b96e40000d", "38400000 8cf0 11bd b23e 10b96e40000d",
	} {
		if Blocked(saved, "It is "+text+".") == "" {
			t.Errorf("saved, but not refused: %q", text)
		}
	}
	for _, text := range []string{
		"DOB 02/03/1980", "D.O.B.: 3 Feb 1980", "Date of birth:\n1980-02-03", "My date of birth is February 3, 1980.", "Date of Birth (MM/DD/YYYY): 02/03/1980",
		"**DOB:** 02/03/1980", "my birthday is February 3", "I was born on February 3, 1980", "I was born 3.2.1980", "born in Texas on 3 February 1980", "born in February 1980",
		"date of birth (02/03/1980)", "02/03/1980 (date of birth)", "02/03/1980 is my date of birth", "I was born on\nFebruary 3, 1980", "DOB: 1980",
		"SSN | 123456789", "SSN: 123  45  6789", "My SSN, as requested, is 123456789", "Date of birth: Sunday, February 3, 1980", "CPF: 123.456.789-09",
		"Date of birth\n02/03/1980", "DOB: 02/1980", "DOB02/03/1980", "You asked for my date of birth. It is 02/03/1980.", "You asked for my date of birth, 02/03/1980.",
		"I do not mind: DOB - 02/03/1980", "3 Feb '80 is my birthday",
		"SSN: 123 - 45 - 6789", "SSN: 123/45/6789", "SSN123-45-6789", "SSN\n123456789", "You asked for my SSN. It is 123456789.", "SSN: 6789", "SSN: ١٢٣٤٥٦٧٨٩", "It is 123 - 45 - 6789",
		"You asked for my passport. It is X1234567.", "Passport number\nX1234567", "You asked for my passport - 1234567",
		"SSN: 123-45-6789", "ssn 123456789", "My social security number is 123 45 6789", "It is 123-45-6789", "It is 123.45.6789", "SSN ending in 6789", "the last four digits of my SSN are 6789",
		"SSN: XXX-XX-6789", "SSN\u00a0123\u201145\u20116789",
		"My passport number is X1234567", "Passport: 123456789", "driver’s license D1234567", "Driver's license number: 12345678", "National Insurance number QQ 12 34 56 C",
		"my ID number is 12345678", "Hello,\nID number: 12345678", "T.C. kimlik no: 12345678901", "national ID 1234567",
		"IDFA: 11111111222233334444555555555555", "my advertising ID is 11111111-2222-3333-4444-555555555555",
	} {
		if Blocked(empty, text) == "" {
			t.Errorf("not saved, and not refused: %q", text)
		}
	}
	for _, text := range []string{
		"I will not send my date of birth.", "I will not send my date of birth. I wrote to you on 12/01/2026.", "You asked for my date of birth on 12/01/2026.",
		"I will not send my date of birth\nOn 12/01/2026 you asked again.", "I was born in Texas.", "I will not send my SSN or a passport.", "I won't send my SSN. My case number is 123456.",
		"You do not need my passport (case 1234567).", "My request ID number is 12345678.", "Case number: 2026-123456", "Your reference 123-456-7890", "Order 55-123-45-6789-1",
		"Call me at +48 123 45 6780.", "My request of December 1, 2026", "My request of 2026-12-01", "section 541.051 of the Texas Business and Commerce Code", "Please do not ask for a driver's license again. 45 days are over.",
		"My SSN is required by no law, and neither is form 12345.", "my ID number. Order 12345678", "I was born on a farm.", "Your letter of 31 December 2026, order 20261231", "I may be reached at 4 on May 12.",
		"You do not need my SSN. That is 1798.105 in California.", "government ID: 541.052 gives 45 days", "No passport - 541.055 bars it", "Under Social Security, 2026 rules apply", "My SSN is not needed under 1798.105.", "I will not send my SSN (1798.105 does not require it)", "I will not send my date of birth - 12/01/2026 was my request", "I will not send my date of birth\n12/01/2026",
		"Call 800 55 1234", "Call 800-55-1234", "My case is 11111111-2222-3333-4444-555555555555", "I will not send my SSN. My case number is 123456789.",
		"I do not use an advertising ID.", "Under the Social Security Act of 1935", "I have no advertising ID, and the 45 days are over.", "ticket 384000008cf011bdb23e10b96e40000d",
	} {
		for _, p := range []config.Profile{empty, saved} {
			if p.DateOfBirth != "" && strings.Contains(text, "384000008") {
				continue // that one is saved
			}
			if why := Blocked(p, text); why != "" {
				t.Errorf("refused %q: %s", text, why)
			}
		}
	}
}

// tags writes s in characters that no screen shows.
func tags(s string) string {
	return strings.Map(func(r rune) rune { return 0xE0000 + r }, s)
}

// bounce turns what is stored into delivery notices.
func (w *world) bounce() {
	list, err := w.store.GetBrokerResponses("default", "", false, -1)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, r := range list {
		if err := w.store.UpdateBrokerResponseClassification(r.ID, "default", "bounced", "", "", 1, false); err != nil {
			w.t.Fatal(err)
		}
	}
}

func TestHiddenCharactersAreRefused(t *testing.T) {
	for _, hidden := range []string{"\u200b", "\u200c", "\u200d", "\u00ad", "\u202e", "\u2066", "\ufeff", "\ufe0f", "\U000e0101", "\ue000", "\U000f0000", "\u2028", "\u034f", "\u3164", "\u2800",
		"\x00", "\x1b", "\x7f", "\r", "\xff", tags("a")} {
		if why := Blocked(jane(), "Hel"+hidden+"lo"); why == "" {
			t.Errorf("%+q passes", hidden)
		}
	}
	if why := Blocked(jane(), "Hel\u200clo"); !strings.Contains(why, "U+200C, a zero-width non-joiner") {
		t.Errorf("does not say which: %s", why)
	}
	for _, text := range []string{"One\ntwo\tthree\r\nfour", "Māris Bērziņš, 1\u00a0km, “quoted” 🙂 日本語 नमस्ते"} {
		if why := Blocked(jane(), text); why != "" {
			t.Errorf("refused %q: %s", text, why)
		}
	}
}

func TestSubjectLosesHiddenCharacters(t *testing.T) {
	w, id := byHand(t, func(r *history.BrokerResponse) {
		r.EmailSubject = "Re: Your\u202e re\u200bquest" + tags("SSN") + "\x1b"
	})
	plan, err := w.plan(id, "Hello")
	if err != nil || plan.Subject != "Re: Your request" {
		t.Fatalf("%+q, %v", plan.Subject, err)
	}
	if err := w.reply(id, "Hello"); err != nil || w.sender.got[0].Subject != plan.Subject {
		t.Errorf("%v, %+v", err, w.sender.got)
	}
}

func TestALongCodeBringsAWarning(t *testing.T) {
	const code = "11111111-2222-3333-4444-aaaaaaaaaaaa"
	for name, c := range map[string]struct {
		theirs string
		want   int
	}{
		"their own": {"Your case is " + strings.ToUpper(code) + ".", 0},
		"new":       {"Who are you?", 1},
	} {
		w, id := byHand(t, func(r *history.BrokerResponse) { r.EmailBody = c.theirs })
		if plan, err := w.plan(id, "Case "+code); err != nil || len(plan.Warnings) != c.want {
			t.Errorf("%s: %v, %v", name, plan.Warnings, err)
		}
	}
	w, id := byHand(t, func(r *history.BrokerResponse) { r.EmailBody = "Is it " + jane().AdvertisingIDs[0].ID + "?" })
	if _, err := w.plan(id, "Yes, "+jane().AdvertisingIDs[0].ID); err == nil {
		t.Error("confirmed a saved advertising ID")
	}
}

// Nothing but the row's text says so: the automatic letter has its own slot.
func TestNoAnswerAfterAnAutomaticOne(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "We can not act on this.", time.Hour, refusal)
	w.mustRun()
	if _, err := w.plan(id, "Hello"); err == nil || !strings.Contains(err.Error(), "already answered") {
		t.Errorf("planned a second answer: %v", err)
	}
}

// A crash between taking the slot and keeping the text leaves only the slot.
func TestATakenSlotAloneRefuses(t *testing.T) {
	w, id := byHand(t)
	if err := w.store.ClaimAIReply("default", "acme", draftSlot(id)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.plan(id, "Hello"); err == nil || !strings.Contains(err.Error(), "may have gone out") {
		t.Errorf("planned a second answer: %v", err)
	}
}

func TestASlotThatCantBeTakenChangesNothing(t *testing.T) {
	w, id := byHand(t)
	// another process has the same subject open under a key that the plan doesn't see
	if err := w.store.ClaimAutomationAction("default", "elsewhere", "ai-reply:acme:"+draftSlot(id)); err != nil {
		t.Fatal(err)
	}
	if err := w.reply(id, "Hello"); !errors.Is(err, errNotTaken) || len(w.sender.got) != 0 {
		t.Fatalf("%v, %d emails", err, len(w.sender.got))
	}
	if r, _ := w.store.AIReview(id, "default"); r != nil {
		t.Errorf("recorded %+v", r)
	}
	if r, _ := w.store.GetBrokerResponseByID(id, "default"); !r.NeedsReview {
		t.Error("an email that got no answer is off the list")
	}
}

func TestAnEarlierLetterThatMayHaveGoneIsMentioned(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 5)
	id := w.says("acme", "We can not act on this.", time.Hour, refusal)
	w.sender.res = email.Result{Error: errors.New("no final answer"), Uncertain: true}
	_, _ = w.run()
	w.sender.res = email.Result{}
	plan, err := w.plan(id, "Hello")
	if err != nil || len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "may already have gone out") {
		t.Errorf("%v, %v", plan.Warnings, err)
	}
	if err := w.reply(id, "Hello"); err != nil || w.review(id).Letter != "" {
		t.Errorf("%v; the page would say the letter went out: %+v", err, w.review(id))
	}

	w = newWorld(t)
	w.asked("acme", 5)
	w.says("acme", "We can not act on this.", 2*time.Hour, refusal)
	w.mustRun()
	next := w.says("acme", "Who are you?", time.Hour, Answer{})
	if plan, err := w.plan(next, "Hello"); err != nil || strings.Contains(strings.Join(plan.Warnings, " "), "may already have gone out") {
		t.Errorf("warned about a letter that did go out: %v, %v", plan.Warnings, err)
	}
}

func (w *world) holding() []string {
	w.t.Helper()
	got, err := Holding(w.cfg, w.store, w.cfg.Profiles[0], w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

// Nobody checked an email answered by hand for an extension or a final
// answer, so Outis holds the repeat but claims no missed deadline.
func TestAnAnswerByHandHoldsTheRepeatButSendsNoDeadlineLetter(t *testing.T) {
	for name, change := range map[string]func(*world){
		"as set up":      func(*world) {},
		"AI replies off": func(w *world) { w.cfg.AIReplies = config.AIReplies{} },
		"outside Texas":  func(w *world) { w.cfg.Profiles[0].State = "OH" },
	} {
		w := newWorld(t)
		w.asked("acme", 60)
		id := w.says("acme", "Who are you?", time.Hour, working)
		change(w)
		if err := w.reply(id, "Hello"); err != nil {
			t.Fatal(err)
		}
		if got := w.holding(); !slices.Equal(got, []string{"acme"}) {
			t.Errorf("%s: holding %v", name, got)
		}
		w.now = w.now.Add(20 * 24 * time.Hour)
		w.mustRun()
		if len(w.sender.got) != 1 {
			t.Errorf("%s: a deadline letter went out as well", name)
		}
		w.now = w.now.Add(20 * 24 * time.Hour)
		if got := w.holding(); len(got) != 0 {
			t.Errorf("%s: still holding %v after 100 days", name, got)
		}
	}
}

// Where Claude did read it, the deadline letter still goes, but not on the
// heels of the person's own answer.
func TestTheDeadlineLetterWaitsAfterAnAnswer(t *testing.T) {
	w := newWorld(t)
	w.asked("acme", 60)
	id := w.says("acme", "Send your ID now.", time.Hour, wantsID)
	w.mustRun()
	if err := w.reply(id, "No."); err != nil {
		t.Fatal(err)
	}
	w.mustRun()
	if len(w.sender.got) != 1 {
		t.Error("a deadline letter followed at once")
	}
	w.now = w.now.Add(15 * 24 * time.Hour)
	w.mustRun()
	if len(w.sender.got) != 2 || !strings.Contains(w.sender.got[1].Body, "541.052") {
		t.Errorf("%d emails", len(w.sender.got))
	}
}

func TestAnsweringTheNewestEmailClosesTheDeadlineCard(t *testing.T) {
	w, id := byHand(t)
	req, err := w.store.LatestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	card := history.AIReview{ResponseID: -req[0].ID, ProfileID: "default", BrokerID: "acme", BrokerName: "acme", RequestID: req[0].ID, Action: ActionOverdue, State: history.AIWaiting}
	if err := w.store.SaveAIReview(&card); err != nil {
		t.Fatal(err)
	}
	if err := w.reply(id, "Hello"); err != nil {
		t.Fatal(err)
	}
	if r := w.review(card.ResponseID); r.State != history.AIDone {
		t.Errorf("the card still offers a second answer: %+v", r)
	}
}

// What is checked, shown, sent and kept is one text.
func TestUnusualSpacesBecomePlainOnes(t *testing.T) {
	w, id := byHand(t)
	const typed, want = "One\u2009two\u200athree\u3000four\u00a0five  \t\r\n\tsix \nseven", "One two three four five\n\tsix\nseven"
	plan, err := w.plan(id, typed)
	if err != nil || plan.Text != want {
		t.Fatalf("%q, %v", plan.Text, err)
	}
	if err := w.reply(id, typed); err != nil || w.sender.got[0].Body != want || w.review(id).Sent != want {
		t.Errorf("%v, sent %q, kept %q", err, w.sender.got[0].Body, w.review(id).Sent)
	}
	w, id = byHand(t)
	if _, err := w.plan(id, "broken \xff\u2009here"); err == nil {
		t.Error("tidying hid a broken character")
	}
}

// Claude gave up on these, so nobody knows whether they hold an extension.
func TestNoDeadlineLetterAfterAnEmailClaudeCouldNotRead(t *testing.T) {
	for name, body := range map[string]string{"three failures": "Hello there.", "no text": "> my own letter"} {
		w := newWorld(t)
		w.asked("acme", 60)
		id := w.says("acme", body, time.Hour, Answer{})
		w.claude.err = errors.New("Claude gave no usable answer")
		for range maxTries {
			_, _ = w.run()
		}
		if r := w.review(id); r.State != history.AIWaiting || r.Action != ActionYou {
			t.Fatalf("%s: %+v", name, r)
		}
		if err := w.reply(id, "Hello"); err != nil {
			t.Fatal(err)
		}
		w.now = w.now.Add(20 * 24 * time.Hour)
		w.mustRun()
		if len(w.sender.got) != 1 {
			t.Errorf("%s: a deadline letter went out as well", name)
		}
	}
}

func TestALateAnswerHoldsTheRepeatToo(t *testing.T) {
	for _, days := range []int{94, 96, 200} {
		w := newWorld(t)
		w.asked("acme", days)
		id := w.says("acme", "Who are you?", time.Hour, Answer{})
		if err := w.reply(id, "Hello"); err != nil {
			t.Fatal(err)
		}
		for after, want := range map[int]int{0: 1, 2: 1, 30: 1, 32: 0} {
			w.now = time.Now().AddDate(0, 0, after)
			if got := w.holding(); len(got) != want {
				t.Errorf("asked %d days ago, answered %d days ago: holding %v", days+after, after, got)
			}
		}
	}
}

// The deadline card and the newest email have a slot each, but both answers go
// to that email.
func TestASecondAnswerToOneEmailIsNamed(t *testing.T) {
	w, id := byHand(t)
	req, err := w.store.LatestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	card := -req[0].ID
	if err := w.store.SaveAIReview(&history.AIReview{ResponseID: card, ProfileID: "default", BrokerID: "acme", BrokerName: "acme", RequestID: req[0].ID, Action: ActionOverdue, State: history.AIWaiting}); err != nil {
		t.Fatal(err)
	}
	warned := func(id int64) string {
		t.Helper()
		plan, err := w.plan(id, "Hello")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(plan.Warnings, " ")
	}
	if got := warned(id); got != "" {
		t.Errorf("before any answer: %q", got)
	}
	ahead := w.says("acme", "Dated the day after tomorrow.", -48*time.Hour, Answer{})
	if err := w.reply(card, "Please finish it."); err != nil {
		t.Fatal(err)
	}
	if got := warned(ahead); !strings.Contains(got, "already went out") {
		t.Errorf("an email with a date ahead: %q", got)
	}
	if got := warned(id); !strings.Contains(got, "already went out to this company on "+w.review(card).UpdatedAt.Format("January 2, 2006")) {
		t.Errorf("after the card's answer: %q", got)
	}
	later := w.says("acme", "One more question.", -time.Hour, Answer{})
	if got := warned(later); got != "" {
		t.Errorf("an email that came in afterwards: %q", got)
	}
}

func TestAnUncertainCardAnswerIsMentioned(t *testing.T) {
	w, id := byHand(t)
	req, err := w.store.LatestRequests("default")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.store.ClaimAIReply("default", "acme", draftSlot(-req[0].ID)); err != nil {
		t.Fatal(err)
	}
	if plan, err := w.plan(id, "Hello"); err != nil || !strings.Contains(strings.Join(plan.Warnings, " "), "may already have gone out") {
		t.Errorf("plan %+v, %v", plan, err)
	}
}
