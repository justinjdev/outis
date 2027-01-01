// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"errors"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

var sentOn = time.Date(2026, time.March, 2, 12, 0, 0, 0, time.UTC)

type stands struct{ group, note, href string }

func TestStanding(t *testing.T) {
	writable := BrokerWithStatus{Broker: broker.Broker{ID: "acme", Email: "privacy@acme.example"}}
	excluded, listed, waiting := writable, writable, writable
	excluded.Excluded, listed.ListedAgain, waiting.Waiting = true, true, true
	sent := func(change func(*history.Record)) *history.Record {
		r := &history.Record{Status: history.StatusSent, PipelineStatus: history.PipelineAwaitingResponse, Template: "generic", SentAt: sentOn}
		if change != nil {
			change(r)
		}
		return r
	}
	stage := func(s history.PipelineStatus) *history.Record {
		return sent(func(r *history.Record) { r.PipelineStatus = s })
	}
	texas := sent(func(r *history.Record) { r.Template = "tdpsa" })
	for name, c := range map[string]struct {
		b         BrokerWithStatus
		req       *history.Record
		action    string
		confirmed time.Time
		days      int // after the letter
		want      stands
	}{
		"listed again beats a confirmation":    {listed, stage(history.PipelineConfirmed), "", sentOn, 1, stands{GroupYou, "Listed you again", "/letters"}},
		"confirmed, no day known":              {writable, stage(history.PipelineConfirmed), "", time.Time{}, 1, stands{GroupGone, "Confirmed", ""}},
		"confirmed":                            {writable, stage(history.PipelineConfirmed), "", sentOn.AddDate(0, 0, 3), 4, stands{GroupGone, "Confirmed March 5", ""}},
		"no data":                              {writable, stage(history.PipelineNoData), "", time.Time{}, 1, stands{GroupGone, "Says it has nothing on you", ""}},
		"something to do":                      {writable, sent(nil), NoteForm, time.Time{}, 1, stands{GroupYou, NoteForm, "/tasks"}},
		"rejected":                             {writable, stage(history.PipelineRejected), "", time.Time{}, 1, stands{GroupYou, "It said no", "/pipeline?status=rejected"}},
		"left out":                             {excluded, nil, "", time.Time{}, 0, stands{GroupNew, "Left out in Settings", "/settings"}},
		"no address":                           {BrokerWithStatus{}, nil, "", time.Time{}, 0, stands{GroupNew, "No working email address", ""}},
		"not written":                          {writable, nil, "", time.Time{}, 0, stands{GroupNew, "Letter not sent yet", "/letters"}},
		"failed":                               {writable, sent(func(r *history.Record) { r.Status = history.StatusFailed }), "", time.Time{}, 1, stands{GroupNew, "The last letter did not arrive", "/letters"}},
		"bounced":                              {waiting, stage(history.PipelineFailed), "", time.Time{}, 1, stands{GroupNew, "The last letter did not arrive", ""}},
		"may not have gone":                    {writable, sent(func(r *history.Record) { r.Status = history.StatusUnconfirmed }), "", time.Time{}, 1, stands{GroupYou, "The letter may not have gone out. Check your Sent mail", "/history"}},
		"its form":                             {writable, sent(func(r *history.Record) { r.Template = history.MethodForm }), "", time.Time{}, 1, stands{GroupWaiting, "You sent its form March 2", ""}},
		"its link opened":                      {writable, sent(func(r *history.Record) { r.Template, r.PipelineStatus = "tdpsa", history.PipelineLinkOpened }), "", time.Time{}, 60, stands{GroupWaiting, noteLinkOpened, ""}},
		"its form, after a letter":             {writable, sent(func(r *history.Record) { r.Template, r.PipelineStatus = "tdpsa", history.PipelineFormFilled }), "", time.Time{}, 60, stands{GroupWaiting, "You sent its form", ""}},
		"Texas, on the last day":               {waiting, texas, "", time.Time{}, 45, stands{GroupWaiting, "Must answer by April 16", ""}},
		"Texas, a day late":                    {writable, texas, "", time.Time{}, 46, stands{GroupYou, "No answer by April 16", "/letters"}},
		"no law, so no deadline to hold it to": {writable, sent(nil), "", time.Time{}, 400, stands{GroupWaiting, "Asked March 2", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			var got stands
			got.group, got.note, got.href = Standing(c.b, c.req, c.action, c.confirmed, sentOn.AddDate(0, 0, c.days))
			if got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// What was decided about a company's reply changes where it stands.
func TestPlaceAfterAReply(t *testing.T) {
	b := BrokerWithStatus{Broker: broker.Broker{ID: "acme", Email: "privacy@acme.example"}}
	rejected := &history.Record{Status: history.StatusSent, PipelineStatus: history.PipelineRejected, Template: "generic", SentAt: sentOn}
	form := &history.Record{Status: history.StatusSent, PipelineStatus: history.PipelineFormRequired, Template: "generic", SentAt: sentOn}
	review := func(state, letter string) replyState {
		return replyState{answered: map[string]history.AIReview{"acme": {ResponseID: 7, State: state, Letter: letter, UpdatedAt: sentOn.AddDate(0, 0, 2)}}}
	}
	summed := review(history.AIWaiting, "")
	summed.answered["acme"] = history.AIReview{ResponseID: 7, State: history.AIWaiting, Summary: "Wants an ID"}
	busy := review(history.AISent, "")
	busy.notes = map[string]string{"acme": noteConfirm}
	for name, c := range map[string]struct {
		h    replyState
		req  *history.Record
		days int
		want stands
	}{
		"waits for the person":     {review(history.AIWaiting, ""), rejected, 3, stands{GroupYou, noteRead, "/replies#r7"}},
		"with what it says":        {summed, rejected, 3, stands{GroupYou, "Wants an ID", "/replies#r7"}},
		"details sent":             {review(history.AISent, aireply.LetterDetails), rejected, 3, stands{GroupWaiting, "Sent the details it asked for March 4", ""}},
		"appealed":                 {review(history.AISent, aireply.LetterAppeal), rejected, 3, stands{GroupWaiting, "Appealed March 4", ""}},
		"reminded":                 {review(history.AISent, aireply.LetterOverdue), rejected, 3, stands{GroupWaiting, "Reminded it of the deadline March 4", ""}},
		"answered by hand":         {review(history.AISent, ""), rejected, 3, stands{GroupWaiting, "You answered March 4", ""}},
		"answered, and 60 days on": {review(history.AISent, ""), rejected, 63, stands{GroupYou, "It said no", "/pipeline?status=rejected"}},
		"its no was left":          {review(history.AILeft, ""), rejected, 3, stands{GroupWaiting, "It said no, and you left it", ""}},
		"something else to do":     {busy, rejected, 3, stands{GroupYou, noteConfirm, "/tasks"}},
		"a form without a link":    {replyState{}, form, 3, stands{GroupYou, NoteForm, "/pipeline?status=form_required"}},
		"asked to do it by email":  {replyState{asked: map[string]time.Time{"acme": sentOn}}, form, 3, stands{GroupWaiting, "Asked to do it by email. Asked March 2", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			var got stands
			got.group, got.note, got.href = c.h.place(b, c.req, sentOn.AddDate(0, 0, c.days))
			if got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestOpenActions(t *testing.T) {
	notes := openActions(history.ActionItems{Tasks: []history.PendingTask{
		{BrokerID: "a", TaskType: history.TaskConfirm}, {BrokerID: "b", TaskType: history.TaskReview}, {BrokerID: "c", TaskType: "captcha"},
	}})
	if notes["a"] != noteConfirm || notes["b"] != "Needs a decision from you" || notes["c"] != NoteForm {
		t.Errorf("%v", notes)
	}
}

func TestFormSettled(t *testing.T) {
	for name, c := range map[string]struct {
		req  *history.Record
		want bool
	}{
		"never asked":         {nil, false},
		"only a letter":       {&history.Record{Status: history.StatusSent, PipelineStatus: history.PipelineFormRequired}, false},
		"form sent":           {&history.Record{Status: history.StatusSent, Template: history.MethodForm}, true},
		"form failed":         {&history.Record{Status: history.StatusFailed, Template: history.MethodForm}, false},
		"link opened":         {&history.Record{Status: history.StatusSent, PipelineStatus: history.PipelineLinkOpened}, true},
		"form after a letter": {&history.Record{Status: history.StatusSent, Template: "tdpsa", PipelineStatus: history.PipelineFormFilled}, true},
		"deleted already":     {&history.Record{PipelineStatus: history.PipelineConfirmed}, true},
		"holds nothing":       {&history.Record{PipelineStatus: history.PipelineNoData}, true},
	} {
		if got := FormSettled(c.req); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestCycleWorkAdds(t *testing.T) {
	all := CycleWork{true, true, true, true, true, true, true}
	if all.Adds(all) || (CycleWork{}).Adds(all) {
		t.Error("nothing new, and it says there is")
	}
	for _, w := range []CycleWork{{Requests: true}, {Mailbox: true}, {Moves: true}, {AIReads: true}, {AILetters: true}, {FormReply: true}, {DailyEmail: true}} {
		if !w.Adds(CycleWork{}) {
			t.Errorf("%+v is new", w)
		}
	}
}

func TestNewestJobOfAProfile(t *testing.T) {
	old, last := &Job{ProfileID: "a", StartedAt: sentOn}, &Job{ProfileID: "a", StartedAt: sentOn.Add(time.Hour)}
	jm := &JobManager{jobs: map[string]*Job{"1": old, "2": last, "3": {ProfileID: "b", StartedAt: sentOn.AddDate(1, 0, 0)}}}
	if jm.Latest("a") != last || jm.Latest("c") != nil {
		t.Error("not the newest job of that profile")
	}
	if jm.AnyStopping() {
		t.Error("nothing is stopping")
	}
	old.Stopping = true
	if !jm.AnyStopping() {
		t.Error("one is stopping")
	}
	old.AddUnconfirmed()
	if old.Unconfirmed != 1 {
		t.Errorf("%d unconfirmed", old.Unconfirmed)
	}
}

func TestBrokerForAndListingCounts(t *testing.T) {
	e := testEnv(t)
	p := person(e)
	if e.BrokerFor(p, "nobody") != nil {
		t.Error("found a broker that isn't there")
	}
	if b := e.BrokerFor(p, "acme"); b == nil || b.Email != "privacy@acme.example" {
		t.Errorf("%+v", b)
	}
	if !containsAnyFold("acme", "x", "ACME Data") || containsAnyFold("acme", "x") {
		t.Error("the search ignores case, and nothing else")
	}
	if again, gone, err := (&Env{}).ListingCounts(p.ID); again != 0 || gone != 0 || err != nil {
		t.Error(again, gone, err)
	}
}

func TestLedger(t *testing.T) {
	e := testEnv(t)
	p := person(e)
	groups, err := (&Env{}).Ledger(p.ID)
	if err != nil || len(groups) != 5 {
		t.Fatal(groups, err)
	}
	for id, stage := range map[string]history.PipelineStatus{
		"acme": history.PipelineAwaitingResponse, "beta": history.PipelineConfirmed, "c": history.PipelineRejected, "d": history.PipelineNoData,
	} {
		r := &history.Record{ProfileID: p.ID, BrokerID: id, BrokerName: "Was " + id, Email: id + "@example.com", Template: "gdpr", Status: history.StatusSent, SentAt: sentOn, PipelineStatus: stage}
		if err := e.Store.Add(r); err != nil {
			t.Fatal(err)
		}
		if err := e.Store.UpdatePipelineStatus(p.ID, id, stage); err != nil {
			t.Fatal(err)
		}
	}
	if groups, err = e.Ledger(p.ID); err != nil {
		t.Fatal(err)
	}
	o := Overview{Groups: groups}
	for id, want := range map[string]Company{
		LedgerWaiting:  {ID: "acme", Name: "Acme Data", Note: "Asked March 2", Href: "/pipeline?status=awaiting_response", Sites: 1},
		LedgerGone:     {ID: "beta", Name: "Beta Data", Note: "Confirmed", Href: "/pipeline?status=confirmed", Sites: 1},
		LedgerRejected: {ID: "c", Name: "Was c", Note: "It said no", Href: "/pipeline?status=rejected", Sites: 1},
		LedgerNoData:   {ID: "d", Name: "Was d", Note: "Says it has nothing on you", Href: "/pipeline?status=no_data_held", Sites: 1},
	} {
		if got := o.In(id).Companies; len(got) != 1 || got[0] != want {
			t.Errorf("%s: %+v, want %+v", id, got, want)
		}
	}
	if got := o.In("nothing"); got.ID != "nothing" || got.Companies != nil {
		t.Errorf("%+v", got)
	}
}

func TestInboxErrorKeepsItsCause(t *testing.T) {
	cause := errors.New("wrong password")
	if err := error(InboxError{cause}); err.Error() != cause.Error() || !errors.Is(err, cause) {
		t.Error(err)
	}
}

func TestRegionNoteFor(t *testing.T) {
	db := &broker.BrokerDatabase{Brokers: []broker.Broker{
		{ID: "a", Email: "a@example.com", Region: "us"}, {ID: "b", Email: "b@example.com", Region: "eu"}, {ID: "c", Email: "c@example.com", Region: "global"},
	}}
	chosen := &config.Config{}
	chosen.Options.Regions = []string{"eu"}
	if RegionNoteFor(db, nil, "DE") != nil || RegionNoteFor(db, &config.Config{}, "US") != nil || RegionNoteFor(db, chosen, "DE") != nil {
		t.Error("a note where there is nothing to say")
	}
	if n := RegionNoteFor(db, &config.Config{}, "DE"); n == nil || n.Country != "Germany" || n.All != 3 || n.EU != 2 {
		t.Errorf("%+v", n)
	}
}
